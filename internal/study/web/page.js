"use strict";
const $ = (id) => document.getElementById(id);
const el = (tag, props = {}, ...kids) => {
  const e = Object.assign(document.createElement(tag), props);
  e.append(...kids);
  return e;
};
const AS_IT_WAS = "", KIT = "kit";
const guard = Object.fromEntries(DATA.safeguards.map((g) => [g.id, g]));
const LENGTH = 9.5; // seconds: every line has the same scale
let picked = AS_IT_WAS, room = null, playing = 0;

const viewOf = (r, pick) => pick === AS_IT_WAS ? r.plain : pick === KIT ? r.kit : r.one[pick];

// strip draws a run: one bar for each tenth of a second, red from the top for the share that failed.
function strip(run, label) {
  const ns = "http://www.w3.org/2000/svg", svg = document.createElementNS(ns, "svg");
  svg.setAttribute("viewBox", `0 0 ${LENGTH * 10} 20`);
  svg.setAttribute("preserveAspectRatio", "none");
  svg.setAttribute("class", "strip");
  svg.setAttribute("role", "img");
  svg.setAttribute("aria-label", label);
  let good = "", bad = "";
  run.good.forEach((g, i) => {
    const n = g + run.bad[i];
    if (!n) return;
    const h = 20 * run.bad[i] / n;
    if (h) bad += `M${i + .1} 0h.8v${h}h-.8z`;
    if (h < 20) good += `M${i + .1} ${h}h.8v${20 - h}h-.8z`;
  });
  for (const [cls, d] of [["g", good], ["b", bad]]) {
    const p = document.createElementNS(ns, "path");
    p.setAttribute("class", cls);
    p.setAttribute("d", d);
    svg.append(p);
  }
  return svg;
}

const amount = (r, v) => r.unit.startsWith("%")
  ? `${v.damage < 9.95 && v.damage > 0 ? v.damage.toFixed(1) : Math.round(v.damage)}% of requests failed`
  : `${Math.round(v.damage).toLocaleString("en")} ${r.unit}`;
const left = (v) => v.share && v.share < .01 ? "under 1% left" : `${Math.round(100 * v.share)}% left`;
const word = { "stopped": "Stopped", "smaller": "Smaller", "no help": "No help", "worse": "Worse" };
const cls = { "stopped": "stopped", "smaller": "smaller", "no help": "same", "worse": "worse" };

function ending(r, v) {
  if (!v) return el("span", { className: "end noplace" }, "No place for it here");
  if (!v.verdict) return el("span", { className: "end" }, amount(r, v));
  const more = v.verdict === "worse" ? `${Math.round(100 * v.share)}% of the damage` : left(v);
  return el("span", { className: "end" }, el("span", { className: cls[v.verdict] }, word[v.verdict]), el("small", {}, more));
}

function options() {
  const count = (id) => DATA.rooms.filter((r) => viewOf(r, id)?.verdict === "stopped").length;
  return [[AS_IT_WAS, "As it happened", ""],
    ...DATA.safeguards.map((g) => [g.id, g.name, count(g.id)]),
    [KIT, "Four of them together", count(KIT)]];
}

function pick(id) {
  picked = id;
  stop();
  for (const b of $("picks").children) {
    const on = b.dataset.id === id;
    b.setAttribute("aria-checked", on);
    b.tabIndex = on ? 0 : -1;
  }
  $("pick").value = id;
  const g = guard[id];
  $("means").textContent = id === AS_IT_WAS ? "No safeguard. This is each outage the way it went, engineers included."
    : id === KIT ? DATA.kit.map((k, i) => i ? guard[k].name[0].toLowerCase() + guard[k].name.slice(1) : guard[k].name).join(", ").replace(/, ([^,]*)$/, " and $1") + ". All four are on at once, wherever they have a place."
    : `${g.means} What it costs: ${g.costs[0].toLowerCase()}${g.costs.slice(1)}`;
  rows();
  if (room) story();
}

function rows() {
  $("rows").replaceChildren(...DATA.rooms.map((r) => {
    const v = viewOf(r, picked);
    const b = el("button", { type: "button", className: "row" + (v ? "" : " none") },
      el("span", {}, el("b", {}, `${r.company} ${r.date.slice(-4)}`), el("small", {}, r.title)),
      strip((v ?? r.plain).run, `${r.company} ${r.date.slice(-4)}: ${amount(r, v ?? r.plain)}`), ending(r, v));
    b.setAttribute("aria-pressed", r === room);
    b.onclick = () => { open(r); $("story").focus({ preventScroll: true }); $("story").scrollIntoView({ behavior: calm ? "auto" : "smooth" }); };
    return b;
  }));
}

function open(r) {
  room = r;
  stop();
  history.replaceState(null, "", "#" + r.id);
  rows();
  story();
}

function story() {
  const r = room, v = viewOf(r, picked) ?? r.plain, shown = viewOf(r, picked) ? picked : AS_IT_WAS;
  const events = el("ol", { className: "events" }, ...v.run.events.map((e) => {
    const li = el("li", {}, el("time", {}, `${e.at.toFixed(1)} s`), el("span", {}, e.text));
    li.dataset.at = e.at;
    return li;
  }));
  const play = el("button", { type: "button", className: "play" }, "Watch in real time");
  play.onclick = () => replay([$("big").querySelector("svg")], events);
  const tried = DATA.safeguards.filter((g) => r.one[g.id]).map((g) => {
    const x = r.one[g.id], name = el("button", { type: "button" }, g.name);
    name.onclick = () => { pick(g.id); $("story").scrollIntoView({ behavior: calm ? "auto" : "smooth" }); };
    return el("tr", {}, el("th", { scope: "row" }, name),
      el("td", {}, ending(r, x), strip(x.run, amount(r, x))),
      el("td", {}, r.places[g.id] + (r.why?.[g.id] ? " " + r.why[g.id] : "")));
  });
  const nowhere = DATA.safeguards.filter((g) => !r.one[g.id] && r.nowhere?.[g.id])
    .map((g) => el("tr", {}, el("th", { scope: "row" }, g.name), el("td", { className: "noplace" }, "No place for it"), el("td", {}, r.nowhere[g.id])));
  const command = `museum run ${r.id}` + (shown === AS_IT_WAS ? "" : ` --with ${v.on.join(",")}`);
  const heading = shown === AS_IT_WAS ? "As it happened" : shown === KIT ? "With the four together" : `With "${guard[shown].name.toLowerCase()}"`;
  $("story").replaceChildren(
    el("h2", {}, `${r.company}: ${r.title}`),
    el("p", { className: "date" }, `${r.date}. It lasted ${r.took[0].toLowerCase()}${r.took.slice(1)}. `, el("a", { href: r.source }, r.id.startsWith("knight") ? "The regulator's report" : "The company's own report")),
    el("p", {}, r.happened),
    el("div", { className: "lines-head" }, el("h3", {}, `${heading}: ${amount(r, v)}`), play),
    el("div", { id: "big" }, strip(v.run, amount(r, v))), events,
    el("div", { className: "top" },
      el("div", {}, el("h3", {}, "What runs here"), el("p", {}, r.rebuilt)),
      el("div", {}, el("h3", {}, "Where it's not like the real one"), el("p", {}, r.different))),
    el("p", {}, "Run it yourself: ", el("code", {}, command)),
    el("h3", { style: "margin-top:28px" }, "What was tried"),
    el("table", { className: "tried" }, el("tbody", {}, ...tried, ...nowhere)));
}

// replay uncovers lines from left to right, as fast as it really went.
const calm = matchMedia("(prefers-reduced-motion: reduce)").matches;
function stop() {
  cancelAnimationFrame(playing);
  document.querySelectorAll(".strip").forEach((s) => { s.style.clipPath = ""; });
  document.querySelectorAll(".events li").forEach((l) => l.classList.remove("later"));
}
function replay(lines, events) {
  stop();
  const began = performance.now();
  const frame = (now) => {
    const at = (now - began) / 1000;
    if (at >= LENGTH) return stop();
    for (const s of lines) s.style.clipPath = `inset(0 ${100 - 100 * at / LENGTH}% 0 0)`;
    if (events) for (const l of events.children) l.classList.toggle("later", l.dataset.at > at);
    playing = requestAnimationFrame(frame);
  };
  playing = requestAnimationFrame(frame);
}

function table() {
  const short = (r) => `${r.company} ${r.date.slice(-4)}`;
  $("all").append(
    el("thead", {}, el("tr", {}, el("th", { scope: "col" }), ...DATA.safeguards.map((g) => el("th", { scope: "col" }, g.name)))),
    el("tbody", {}, ...DATA.rooms.map((r) => el("tr", {}, el("th", { scope: "row" }, short(r)), ...DATA.safeguards.map((g) => {
      const v = r.one[g.id];
      return v ? el("td", { className: cls[v.verdict] }, word[v.verdict], el("span", {}, `${Math.round(100 * v.share)}%`)) : el("td");
    })))));
}

for (const [id, name, n] of options()) {
  const b = el("button", { type: "button", className: id === KIT ? "apart" : "" }, el("span", {}, name), n === "" ? "" : el("i", {}, n ? `stops ${n}` : "stops none"));
  b.setAttribute("role", "radio");
  b.dataset.id = id;
  b.onclick = () => pick(id);
  $("picks").append(b);
  $("pick").append(el("option", { value: id }, n === "" ? name : `${name} (${n ? `stops ${n}` : "stops none"})`));
}
$("pick").onchange = (e) => pick(e.target.value);
$("picks").onkeydown = (e) => {
  const step = { ArrowDown: 1, ArrowRight: 1, ArrowUp: -1, ArrowLeft: -1 }[e.key];
  if (!step) return;
  e.preventDefault();
  const all = [...$("picks").children], next = all[(all.findIndex((b) => b.dataset.id === picked) + step + all.length) % all.length];
  pick(next.dataset.id);
  next.focus();
};
$("watch").onclick = () => replay([...$("rows").querySelectorAll(".strip")]);
table();
room = DATA.rooms.find((r) => r.id === location.hash.slice(1)) ?? DATA.rooms.find((r) => r.id === "aws-2025");
pick(AS_IT_WAS);
