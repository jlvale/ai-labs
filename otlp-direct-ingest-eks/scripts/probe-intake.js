// Runs inside the checkout-node pod (stdin): POSTs an empty OTLP payload with the pod's own
// DD_API_KEY. 200 = key valid for DD_SITE and egress OK; 403 = wrong key or wrong site.
fetch(`https://otlp.${process.env.DD_SITE}/v1/traces`, {
  method: 'POST',
  headers: { 'content-type': 'application/json', 'dd-api-key': process.env.DD_API_KEY },
  body: JSON.stringify({ resourceSpans: [] }),
})
  .then(async (r) => console.log('OTLP intake:', r.status, (await r.text()).slice(0, 200)))
  .catch((e) => console.log('OTLP intake unreachable:', e.message));
