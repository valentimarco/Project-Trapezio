// Placeholder frontend; the real one replaces this directory.
const apiUrl = process.env.API_URL ?? "http://localhost:8080";

const page = `<!doctype html>
<html>
<head><meta charset="utf-8"><title>gyver</title></head>
<body>
<h1>gyver</h1>
<pre id="out">checking API…</pre>
<script>
fetch(${JSON.stringify(apiUrl)} + "/healthz")
  .then(r => r.text().then(t => ({ status: r.status, body: t })))
  .then(r => { document.getElementById("out").textContent = r.status + " " + r.body; })
  .catch(e => { document.getElementById("out").textContent = "error: " + e; });
</script>
</body>
</html>`;

Bun.serve({
  port: 3000,
  fetch: () => new Response(page, { headers: { "content-type": "text/html; charset=utf-8" } }),
});
