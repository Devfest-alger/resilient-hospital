"use strict";
// Received text is always set with textContent: it is shown, never run.
const $ = (id) => document.getElementById(id);

function item(parts) {
  const li = document.createElement("li");
  for (const [text, cls] of parts) {
    const span = document.createElement("span");
    span.textContent = text;
    if (cls) span.className = cls;
    li.append(span, " ");
  }
  return li;
}

function when(t) {
  if (!t || t.startsWith("0001-")) return "never";
  const d = new Date(t);
  return isNaN(d) ? t : d.toLocaleTimeString();
}

async function call(path, body) {
  const r = await fetch(path, body === undefined ? {} : {
    method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body),
  });
  const data = await r.json();
  if (!r.ok) throw new Error(data.error || r.statusText);
  return data;
}

function show(s) {
  $("hospital").textContent = s.hospital;
  $("switch").hidden = !s.demo;
  $("cut").checked = s.cut;
  $("peers").replaceChildren(...s.peers.map((p) => item([
    [p.name, "name"],
    p.reachable ? ["reachable", "ok"] : ["unreachable, last seen " + when(p.last_seen), "bad"],
    [p.waiting ? p.waiting + " waiting" : "", ""],
  ])));
  const to = $("to");
  const chosen = to.value;
  to.replaceChildren(...s.peers.map((p) => new Option(p.name, p.name)));
  if (chosen) to.value = chosen;
  $("sent").replaceChildren(...s.sent.map((m) => item([
    ["to " + m.to, "name"], [m.text, "text"], [when(m.at), "time"],
    [m.state === "delivered" ? "Delivered" : m.state === "waiting" ? "Waiting" : "Failed", m.state],
  ])));
  $("received").replaceChildren(...s.received.map((m) => item([
    ["from " + m.from, "name"], [m.text, "text"], [when(m.at), "time"],
  ])));
}

async function refresh() {
  try {
    show(await call("api/state"));
    $("error").hidden = true;
  } catch (e) {
    $("error").textContent = "This hospital's program does not answer: " + e.message;
    $("error").hidden = false;
  }
}

$("send").addEventListener("submit", async (e) => {
  e.preventDefault();
  try {
    await call("api/send", { to: $("to").value, text: $("text").value });
    $("text").value = "";
  } catch (err) {
    $("error").textContent = err.message;
    $("error").hidden = false;
  }
  refresh();
});

$("cut").addEventListener("change", async () => {
  try { await call("api/cut", { cut: $("cut").checked }); } catch (err) { $("error").textContent = err.message; $("error").hidden = false; }
  refresh();
});

refresh();
setInterval(refresh, 2000);
