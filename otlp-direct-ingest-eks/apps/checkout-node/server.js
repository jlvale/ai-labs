// checkout-node: Express front service. /checkout calls inventory-go twice
// (lookup + reserve) so each request produces one distributed trace Node -> Go.
const express = require('express');
const { trace, SpanStatusCode } = require('@opentelemetry/api');

const tracer = trace.getTracer('checkout-node');
const INVENTORY_URL = process.env.INVENTORY_URL || 'http://inventory-go:8080';
const PORT = Number(process.env.PORT || 3000);
const PRICES = { 'sku-apple': 1.2, 'sku-banana': 0.5, 'sku-coffee': 9.9, 'sku-tea': 4.75 };

const log = (msg, fields = {}) => {
  const sc = trace.getActiveSpan()?.spanContext();
  console.log(JSON.stringify({ msg, ...fields, trace_id: sc?.traceId, span_id: sc?.spanId }));
};

async function callInventory(path, init) {
  const res = await fetch(`${INVENTORY_URL}${path}`, init);
  const body = await res.json();
  return { status: res.status, body };
}

const app = express();
app.use(express.json());

app.get('/healthz', (_req, res) => res.sendStatus(200));

app.get('/checkout', async (req, res) => {
  const sku = req.query.sku || 'sku-coffee';
  const qty = Number(req.query.qty || 1);
  trace.getActiveSpan()?.setAttributes({ 'app.sku': sku, 'app.qty': qty });

  try {
    const stock = await callInventory(`/inventory/${encodeURIComponent(sku)}`);
    if (stock.status !== 200) return res.status(502).json({ error: 'inventory unavailable', detail: stock.body });

    const total = await tracer.startActiveSpan('checkout.calculate_total', async (span) => {
      await new Promise((r) => setTimeout(r, 5 + Math.random() * 25));
      const value = Number(((PRICES[sku] ?? 1) * qty).toFixed(2));
      span.setAttribute('app.order_total', value);
      span.end();
      return value;
    });

    const reserve = await callInventory('/reserve', {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ sku, qty }),
    });
    if (reserve.status !== 200) {
      trace.getActiveSpan()?.setStatus({ code: SpanStatusCode.ERROR, message: reserve.body.error });
      return res.status(reserve.status === 409 ? 409 : 502).json(reserve.body);
    }

    log('checkout ok', { sku, qty, total });
    res.json({ sku, qty, total, reserved: reserve.body.reserved });
  } catch (err) {
    const span = trace.getActiveSpan();
    span?.recordException(err);
    span?.setStatus({ code: SpanStatusCode.ERROR, message: err.message });
    log('checkout failed', { error: err.message });
    res.status(500).json({ error: err.message });
  }
});

app.listen(PORT, () => log('checkout-node listening', { port: PORT }));
