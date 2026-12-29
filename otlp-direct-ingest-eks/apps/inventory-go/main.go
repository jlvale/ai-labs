// inventory-go: Go service instrumented with the OpenTelemetry SDK, exporting
// traces straight to the Datadog OTLP traces intake (no Agent, no Collector).
// Docs: https://docs.datadoghq.com/opentelemetry/setup/otlp_ingest/traces/
package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

var tracer = otel.Tracer("inventory-go")

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// initTracer wires the OTLP http/protobuf exporter exactly as the Datadog docs
// describe: endpoint otlp.<DD_SITE>, path /v1/traces, dd-api-key + compute_stats headers.
func initTracer(ctx context.Context) (func(context.Context) error, error) {
	exporter, err := otlptracehttp.New(ctx,
		otlptracehttp.WithEndpoint("otlp."+getenv("DD_SITE", "datadoghq.com")),
		otlptracehttp.WithURLPath("/v1/traces"),
		otlptracehttp.WithHeaders(map[string]string{
			"dd-api-key":           os.Getenv("DD_API_KEY"),
			"dd-otel-span-mapping": getenv("DD_OTEL_SPAN_MAPPING", `{"span_name_as_resource_name":true}`),
			"compute_stats":        "true",
		}),
	)
	if err != nil {
		return nil, err
	}

	// OTEL_SERVICE_NAME and OTEL_RESOURCE_ATTRIBUTES come from the pod spec.
	res, err := resource.New(ctx,
		resource.WithFromEnv(),
		resource.WithTelemetrySDK(),
		resource.WithHost(),
	)
	if err != nil {
		return nil, err
	}

	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(res),
	)
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{}, propagation.Baggage{},
	))
	return tp.Shutdown, nil
}

// lookupStock fakes a database call so Datadog shows an inferred "postgres" peer.
func lookupStock(ctx context.Context, sku string) (int, error) {
	_, span := tracer.Start(ctx, "postgres.query",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			attribute.String("db.system", "postgresql"),
			attribute.String("db.name", "inventory"),
			attribute.String("db.statement", "SELECT qty FROM stock WHERE sku = $1"),
			attribute.String("peer.service", "inventory-db"),
			attribute.String("server.address", "inventory-db"),
		))
	defer span.End()

	time.Sleep(time.Duration(5+rand.IntN(40)) * time.Millisecond)
	if rand.IntN(100) < 3 {
		err := errors.New("connection reset by peer")
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return 0, err
	}
	return rand.IntN(50), nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func logWithTrace(ctx context.Context, msg string, args ...any) {
	sc := trace.SpanContextFromContext(ctx)
	args = append(args, "trace_id", sc.TraceID().String(), "span_id", sc.SpanID().String())
	slog.InfoContext(ctx, msg, args...)
}

func handleInventory(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sku := r.PathValue("sku")
	trace.SpanFromContext(ctx).SetAttributes(attribute.String("app.sku", sku))

	qty, err := lookupStock(ctx, sku)
	if err != nil {
		trace.SpanFromContext(ctx).SetStatus(codes.Error, err.Error())
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	logWithTrace(ctx, "inventory lookup", "sku", sku, "qty", qty)
	writeJSON(w, http.StatusOK, map[string]any{"sku": sku, "qty": qty})
}

func handleReserve(w http.ResponseWriter, r *http.Request) {
	ctx, span := tracer.Start(r.Context(), "inventory.reserve")
	defer span.End()

	var body struct {
		SKU string `json:"sku"`
		Qty int    `json:"qty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.SKU == "" {
		span.SetStatus(codes.Error, "bad request")
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "sku and qty required"})
		return
	}
	span.SetAttributes(attribute.String("app.sku", body.SKU), attribute.Int("app.qty", body.Qty))

	stock, err := lookupStock(ctx, body.SKU)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	if stock < body.Qty {
		span.AddEvent("out_of_stock", trace.WithAttributes(attribute.Int("app.stock", stock)))
		writeJSON(w, http.StatusConflict, map[string]any{"error": "out of stock", "stock": stock})
		return
	}
	logWithTrace(ctx, "reserved", "sku", body.SKU, "qty", body.Qty)
	writeJSON(w, http.StatusOK, map[string]any{"reserved": body.Qty, "sku": body.SKU})
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	shutdown, err := initTracer(ctx)
	if err != nil {
		slog.Error("tracer init failed", "err", err)
		os.Exit(1)
	}

	// One otelhttp server span per route; /healthz stays untraced.
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	route := func(pattern string, h http.HandlerFunc) {
		mux.Handle(pattern, otelhttp.NewHandler(h, pattern))
	}
	route("GET /inventory/{sku}", handleInventory)
	route("POST /reserve", handleReserve)

	srv := &http.Server{Addr: ":" + getenv("PORT", "8080"), Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		slog.Info("inventory-go listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server error", "err", err)
			stop()
		}
	}()

	<-ctx.Done()
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(sctx)
	_ = shutdown(sctx)
}
