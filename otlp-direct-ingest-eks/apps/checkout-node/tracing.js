// Loaded with `node --require ./tracing.js` before the app.
// OpenTelemetry Node SDK exporting straight to the Datadog OTLP traces intake
// (no Agent, no Collector). Docs: https://docs.datadoghq.com/opentelemetry/setup/otlp_ingest/traces/?tab=javascript
const { NodeSDK } = require('@opentelemetry/sdk-node');
const { getNodeAutoInstrumentations } = require('@opentelemetry/auto-instrumentations-node');
const { OTLPTraceExporter } = require('@opentelemetry/exporter-trace-otlp-proto'); // OTLP http/protobuf exporter

const site = process.env.DD_SITE || 'datadoghq.com';

const exporter = new OTLPTraceExporter({
  url: `https://otlp.${site}/v1/traces`,
  headers: {
    'dd-api-key': process.env.DD_API_KEY,
    'dd-otel-span-mapping': process.env.DD_OTEL_SPAN_MAPPING || '{"span_name_as_resource_name":true}',
    'compute_stats': 'true',
  },
});

// OTEL_SERVICE_NAME and OTEL_RESOURCE_ATTRIBUTES come from the pod spec.
const sdk = new NodeSDK({
  traceExporter: exporter,
  instrumentations: [
    getNodeAutoInstrumentations({
      '@opentelemetry/instrumentation-fs': { enabled: false },
      '@opentelemetry/instrumentation-http': {
        ignoreIncomingRequestHook: (req) => req.url === '/healthz',
      },
    }),
  ],
});

sdk.start();

const shutdown = () => sdk.shutdown().finally(() => process.exit(0));
process.on('SIGTERM', shutdown);
process.on('SIGINT', shutdown);
