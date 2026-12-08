/* Detention & Demurrage Claim Capturer — the interface. All the arithmetic is
   done by the Go binary; this file only gathers input and draws results. */
(function () {
  "use strict";

  function byId(id) { return document.getElementById(id); }
  function esc(s) {
    return String(s === undefined || s === null ? "" : s).replace(/[&<>"']/g, function (c) {
      return { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c];
    });
  }

  var flashTimer = null;
  function flash(message, level) {
    var el = byId("flash");
    el.textContent = message;
    el.setAttribute("data-level", level || "ok");
    el.hidden = false;
    clearTimeout(flashTimer);
    flashTimer = setTimeout(function () { el.hidden = true; }, 6000);
  }
  function fail(err) { flash(err && err.message ? err.message : String(err), "bad"); }

  function api(method, path, body) {
    var options = { method: method, headers: {} };
    if (body instanceof Blob) {
      options.body = body;
    } else if (body !== undefined) {
      options.headers["Content-Type"] = "application/json";
      options.body = JSON.stringify(body);
    }
    return fetch(path, options).then(function (response) {
      var type = response.headers.get("Content-Type") || "";
      if (type.indexOf("application/json") < 0) {
        if (!response.ok) throw new Error("the tool returned " + response.status);
        return response.text();
      }
      return response.json().then(function (payload) {
        if (!response.ok) throw new Error((payload && payload.error) || ("the tool returned " + response.status));
        return payload;
      });
    });
  }

  /* ---------- money: strings to minor units, never through a float ---------- */

  function toMinor(raw) {
    var s = String(raw || "").replace(/[₹₱,\s]/g, "");
    if (s === "") return 0;
    if (!/^\d*(\.\d{0,2})?$/.test(s) || s === ".") throw new Error("“" + raw + "” is not an amount with at most two decimals");
    var parts = s.split(".");
    var frac = ((parts[1] || "") + "00").slice(0, 2);
    return parseInt(parts[0] || "0", 10) * 100 + parseInt(frac, 10);
  }
  function plain(minor) {
    var v = Math.abs(minor), sign = minor < 0 ? "-" : "";
    var f = String(v % 100);
    return sign + Math.floor(v / 100) + "." + (f.length < 2 ? "0" + f : f);
  }
  function money(minor, cur) {
    var p = plain(minor), sign = "";
    if (p.charAt(0) === "-") { sign = "-"; p = p.slice(1); }
    var whole = p.split(".")[0], frac = p.split(".")[1];
    var head = whole.slice(0, -3), tail = whole.slice(-3);
    if (head) {
      var size = cur === "INR" ? 2 : 3, groups = [];
      while (head.length > size) { groups.unshift(head.slice(-size)); head = head.slice(0, -size); }
      groups.unshift(head);
      tail = groups.join(",") + "," + tail;
    }
    return sign + (cur === "PHP" ? "₱" : "₹") + tail + "." + frac;
  }
  /* hours typed as "4" or "4.5" to whole minutes */
  function hoursToMin(raw) {
    var s = String(raw || "0").trim();
    if (!/^\d+(\.\d+)?$/.test(s)) throw new Error("“" + raw + "” is not a number of hours");
    var parts = s.split(".");
    var frac = ((parts[1] || "") + "00").slice(0, 2);
    return parseInt(parts[0], 10) * 60 + Math.round(parseInt(frac, 10) * 60 / 100);
  }
  function minToHours(min) { return String(Math.round(min / 60 * 100) / 100); }
  function hm(min) { return min < 60 ? min + "m" : Math.floor(min / 60) + "h " + ("0" + (min % 60)).slice(-2) + "m"; }
  /* percent typed as "18" or "12.5" to basis points */
  function toBps(raw) { return toMinor(raw); }

  /* ---------- time: datetime-local inputs to ISO with this machine's offset ---------- */

  function pad(n) { return (n < 10 ? "0" : "") + n; }
  function isoLocal(d) {
    var off = -d.getTimezoneOffset(), sign = off >= 0 ? "+" : "-";
    off = Math.abs(off);
    return d.getFullYear() + "-" + pad(d.getMonth() + 1) + "-" + pad(d.getDate()) + "T" + pad(d.getHours()) + ":" +
      pad(d.getMinutes()) + ":" + pad(d.getSeconds()) + sign + pad(Math.floor(off / 60)) + ":" + pad(off % 60);
  }
  function fromInput(v) { return v ? isoLocal(new Date(v)) : null; }
  function toInput(iso) {
    if (!iso || iso.indexOf("0001-") === 0) return "";
    var d = new Date(iso);
    return d.getFullYear() + "-" + pad(d.getMonth() + 1) + "-" + pad(d.getDate()) + "T" + pad(d.getHours()) + ":" + pad(d.getMinutes());
  }
  function logged(iso) { return iso && iso.indexOf("0001-") !== 0; }
  function when(iso) {
    if (!logged(iso)) return "—";
    var d = new Date(iso);
    return d.toLocaleDateString(undefined, { day: "2-digit", month: "short" }) + " " + pad(d.getHours()) + ":" + pad(d.getMinutes());
  }
  function today() { return isoLocal(new Date()).slice(0, 10); }

  /* ---------- state ---------- */

  var state = null;
  function contractById(id) {
    for (var i = 0; i < state.contracts.length; i++) if (state.contracts[i].id === id) return state.contracts[i];
    return null;
  }
  function tripById(id) {
    for (var i = 0; i < state.trips.length; i++) if (state.trips[i].id === id) return state.trips[i];
    return null;
  }

  function load() {
    return api("GET", "api/state").then(function (s) {
      state = s;
      byId("data-file").textContent = s.dataFile.split(/[\\/]/).pop();
      byId("data-file").title = "Your trip log: " + s.dataFile;
      byId("paths").textContent = "Data file: " + s.dataFile + " · photos: " + s.photoDir + ". Back up by copying both.";
      renderBoard();
      renderGateStops();
      renderTrips();
      renderContracts();
      renderClaims();
      renderBusiness();
    }).catch(fail);
  }

  /* ---------- tabs ---------- */

  document.querySelectorAll("[data-tab]").forEach(function (button) {
    button.addEventListener("click", function () { showTab(button.getAttribute("data-tab")); });
  });
  function showTab(name) {
    document.querySelectorAll("[data-tab]").forEach(function (b) {
      b.setAttribute("aria-pressed", b.getAttribute("data-tab") === name ? "true" : "false");
    });
    document.querySelectorAll(".panel").forEach(function (p) { p.hidden = p.id !== "panel-" + name; });
  }

  /* ---------- board ---------- */

  var statusLabel = { not_arrived: "not arrived", running: "clock running", within: "within free", breach: "detention owed", forfeited: "forfeited (late)" };
  var statusColour = { not_arrived: "grey", running: "amber", within: "green", breach: "red", forfeited: "grey" };

  function renderBoard() {
    var counts = { running: 0, breach: 0, within: 0, not_arrived: 0 };
    var owed = {};
    state.board.forEach(function (r) {
      if (counts[r.status] !== undefined) counts[r.status]++;
      if (r.status === "breach" && !r.claimedBy) owed[r.currency] = (owed[r.currency] || 0) + r.amount;
    });
    var html = '<div class="c amber"><div class="n">' + counts.running + '</div><div class="l">clocks running</div></div>' +
      '<div class="c red"><div class="n">' + counts.breach + '</div><div class="l">stops past free time</div></div>' +
      '<div class="c green"><div class="n">' + counts.within + '</div><div class="l">within free time</div></div>';
    Object.keys(owed).forEach(function (cur) {
      html += '<div class="c red"><div class="n">' + esc(money(owed[cur], cur)) + '</div><div class="l">owed, not yet claimed</div></div>';
    });
    byId("counts").innerHTML = html;

    if (!state.board.length) {
      byId("board-body").innerHTML = '<tr><td colspan="10" class="empty">No stops yet. Add a contract, then a trip, then log the gate.</td></tr>';
      return;
    }
    byId("board-body").innerHTML = state.board.map(function (r) {
      var second = r.status === "running" ? (r.basis === "elapsed" ? "free till " + when(r.freeEndsAt) : "in yard") : when(r.gateOut);
      var over = r.basis === "calendar_day" ? (r.days ? r.units + " day(s)" : "") : (r.gateIn && logged(r.gateIn) ? hm(r.chargeableMin) : "");
      var flags = r.proof.flags.length ? ' title="' + esc(r.proof.flags.join("\n")) + '"' : "";
      var claim = r.claimedBy ? esc(r.claimedBy) : (r.pastWindow ? '<span class="chip red">past claim window</span>' : "");
      return "<tr>" +
        '<td><span class="chip ' + statusColour[r.status] + '">' + esc(statusLabel[r.status]) + "</span></td>" +
        "<td><strong>" + esc(r.vehicle) + '</strong><br><span class="muted">' + esc(r.document) + "</span></td>" +
        "<td>" + esc(r.party) + "</td>" +
        "<td>" + esc(r.kind) + "<br>" + esc(r.place) + "</td>" +
        "<td>" + when(r.gateIn) + "</td>" +
        "<td>" + esc(second) + "</td>" +
        '<td class="num">' + esc(over) + "</td>" +
        '<td class="num">' + (r.amount ? esc(money(r.amount, r.currency)) : "—") + (r.capped ? '<br><span class="muted">capped</span>' : "") + "</td>" +
        "<td>" + (r.status === "not_arrived" ? "" : '<span class="grade ' + esc(r.proof.grade) + '"' + flags + ">" + esc(r.proof.grade) + "</span>") + "</td>" +
        "<td>" + claim + "</td></tr>";
    }).join("");
  }

  /* ---------- gate log ---------- */

  function openStops() {
    var out = [];
    state.trips.forEach(function (t) {
      t.stops.forEach(function (s) {
        if (!logged(s.gateOut.at)) out.push({ trip: t, stop: s });
      });
    });
    return out;
  }

  function renderGateStops() {
    var select = byId("gate-stop"), keep = select.value;
    var stops = openStops();
    select.innerHTML = stops.length ? stops.map(function (o) {
      var c = contractById(o.trip.contractId);
      var tag = logged(o.stop.gateIn.at) ? "inside since " + when(o.stop.gateIn.at) : "awaiting gate-in";
      return '<option value="' + esc(o.trip.id + "/" + o.stop.id) + '">' + esc(o.trip.vehicle + " · " + o.stop.kind + " at " + o.stop.place +
        " · " + (c ? c.party : "") + " — " + tag) + "</option>";
    }).join("") : '<option value="">No stop is waiting for a gate log</option>';
    if (keep) select.value = keep;
    gateStateChanged();
  }

  function selectedStop() {
    var v = byId("gate-stop").value;
    if (!v) return null;
    var ids = v.split("/"), trip = tripById(ids[0]);
    if (!trip) return null;
    for (var i = 0; i < trip.stops.length; i++) if (trip.stops[i].id === ids[1]) return { trip: trip, stop: trip.stops[i] };
    return null;
  }

  function gateStateChanged() {
    var sel = selectedStop();
    byId("gate-submit").disabled = !sel;
    if (!sel) { byId("gate-state").textContent = ""; return; }
    var inside = logged(sel.stop.gateIn.at);
    byId("gate-submit").textContent = inside ? "Log gate-out" : "Log gate-in";
    byId("gate-state").textContent = inside
      ? "Gated in " + when(sel.stop.gateIn.at) + (sel.stop.gateIn.live ? " (live)" : " (typed)") + ". The next log closes the stop."
      : sel.stop.appointment ? "Appointment " + when(sel.stop.appointment) + "." : "No appointment recorded.";
  }
  byId("gate-stop").addEventListener("change", gateStateChanged);
  byId("gate-typed").addEventListener("change", function () {
    byId("gate-at").disabled = !this.checked;
    if (this.checked && !byId("gate-at").value) byId("gate-at").value = toInput(isoLocal(new Date()));
  });
  byId("gate-photo").addEventListener("change", function () {
    var img = byId("gate-preview"), file = this.files && this.files[0];
    if (img.src) URL.revokeObjectURL(img.src);
    img.hidden = !file;
    if (file) img.src = URL.createObjectURL(file);
  });

  function position() {
    if (!byId("gate-geo").checked) return Promise.resolve(null);
    if (!navigator.geolocation || !window.isSecureContext) {
      byId("gate-geo-note").textContent = "This browser will not give a position here (it needs localhost or https). Logged without one.";
      return Promise.resolve(null);
    }
    return new Promise(function (resolve) {
      navigator.geolocation.getCurrentPosition(function (p) {
        resolve({ lat: p.coords.latitude, lon: p.coords.longitude, accuracyM: Math.round(p.coords.accuracy || 0) });
      }, function (err) {
        byId("gate-geo-note").textContent = "No position: " + err.message + ". Logged without one.";
        resolve(null);
      }, { enableHighAccuracy: true, timeout: 15000, maximumAge: 60000 });
    });
  }

  byId("gate-form").addEventListener("submit", function (event) {
    event.preventDefault();
    var sel = selectedStop();
    if (!sel) return;
    var which = logged(sel.stop.gateIn.at) ? "out" : "in";
    var typed = byId("gate-typed").checked;
    var at = typed ? fromInput(byId("gate-at").value) : null;
    if (typed && !at) { flash("Type the time the truck went through the gate.", "bad"); return; }
    var file = byId("gate-photo").files[0];
    byId("gate-submit").disabled = true;
    var upload = file ? api("POST", "api/photo", file).then(function (r) { return r.sha256; }) : Promise.resolve("");
    Promise.all([upload, position()]).then(function (got) {
      return api("POST", "api/gate", {
        tripId: sel.trip.id, stopId: sel.stop.id, which: which, live: !typed,
        at: at || "0001-01-01T00:00:00Z", geo: got[1], photo: got[0], note: byId("gate-note").value
      });
    }).then(function () {
      flash("Gate-" + which + " logged for " + sel.trip.vehicle + " at " + sel.stop.place + ".", "ok");
      byId("gate-form").reset();
      byId("gate-at").disabled = true;
      byId("gate-preview").hidden = true;
      return load();
    }).catch(fail).then(function () { byId("gate-submit").disabled = false; gateStateChanged(); });
  });

  /* ---------- trips ---------- */

  function stopRow(s) {
    s = s || { kind: "loading", place: "", exclusions: [], gateIn: {}, gateOut: {} };
    var div = document.createElement("div");
    div.className = "stoprow";
    div.dataset.id = s.id || "";
    div.dataset.gate = JSON.stringify({ gateIn: s.gateIn || {}, gateOut: s.gateOut || {} });
    div.innerHTML =
      '<div class="row4">' +
      '<div class="field"><label>Kind</label><select data-k="kind"><option value="loading">Loading</option><option value="unloading">Unloading</option></select></div>' +
      '<div class="field"><label>Place</label><input type="text" data-k="place" maxlength="120" required></div>' +
      '<div class="field"><label>Appointment <span class="hint">optional</span></label><input type="datetime-local" data-k="appointment"></div>' +
      '<div class="field"><label>Site lat, lon <span class="hint">optional, for the geofence</span></label><input type="text" data-k="site" placeholder="12.9716, 77.5946"></div>' +
      "</div>" +
      '<div class="row4">' +
      '<div class="field"><label>Gate-in <span class="hint">typed correction</span></label><input type="datetime-local" data-k="in"></div>' +
      '<div class="field"><label>Gate-out <span class="hint">typed correction</span></label><input type="datetime-local" data-k="out"></div>' +
      '<div class="field excl"><label>Excluded time <span class="hint">one per line: from | to | reason</span></label><textarea data-k="excl" rows="2" placeholder="2026-11-03 12:00 | 2026-11-03 13:30 | truck breakdown in bay"></textarea></div>' +
      '<div class="field"><label>&nbsp;</label><button class="btn ghost" type="button" data-remove>Remove stop</button></div>' +
      "</div>";
    div.querySelector('[data-k="kind"]').value = s.kind;
    div.querySelector('[data-k="place"]').value = s.place || "";
    div.querySelector('[data-k="appointment"]').value = toInput(s.appointment);
    div.querySelector('[data-k="site"]').value = s.site ? s.site.lat + ", " + s.site.lon : "";
    div.querySelector('[data-k="in"]').value = toInput(s.gateIn && s.gateIn.at);
    div.querySelector('[data-k="out"]').value = toInput(s.gateOut && s.gateOut.at);
    div.querySelector('[data-k="excl"]').value = (s.exclusions || []).map(function (x) {
      return toInput(x.from).replace("T", " ") + " | " + toInput(x.to).replace("T", " ") + " | " + x.reason;
    }).join("\n");
    div.querySelector("[data-remove]").addEventListener("click", function () { div.remove(); });
    byId("trip-stops").appendChild(div);
  }

  function readStop(div) {
    var get = function (k) { return div.querySelector('[data-k="' + k + '"]').value.trim(); };
    var gate = JSON.parse(div.dataset.gate);
    var stop = { id: div.dataset.id, kind: get("kind"), place: get("place"), exclusions: [] };
    if (get("appointment")) stop.appointment = fromInput(get("appointment"));
    if (get("site")) {
      var ll = get("site").split(",").map(function (x) { return Number(x.trim()); });
      if (ll.length !== 2 || isNaN(ll[0]) || isNaN(ll[1])) throw new Error("Site position must be “lat, lon”.");
      stop.site = { lat: ll[0], lon: ll[1] };
    }
    stop.gateIn = editedGate(gate.gateIn, get("in"));
    stop.gateOut = editedGate(gate.gateOut, get("out"));
    get("excl").split("\n").forEach(function (line, i) {
      if (!line.trim()) return;
      var p = line.split("|").map(function (x) { return x.trim(); });
      var from = new Date(p[0].replace(" ", "T")), to = new Date((p[1] || "").replace(" ", "T"));
      if (p.length < 3 || isNaN(from) || isNaN(to)) throw new Error("Excluded time, line " + (i + 1) + ": write “from | to | reason”.");
      stop.exclusions.push({ from: isoLocal(from), to: isoLocal(to), reason: p.slice(2).join(" | ") });
    });
    return stop;
  }

  /* A typed correction keeps the photo and position but is no longer a live reading. */
  function editedGate(old, typed) {
    if (!typed) return {};
    if (logged(old.at) && toInput(old.at) === typed) return old;
    var out = {};
    Object.keys(old || {}).forEach(function (k) { out[k] = old[k]; });
    out.at = fromInput(typed);
    out.live = false;
    out.recordedAt = isoLocal(new Date());
    return out;
  }

  function resetTrip() {
    byId("trip-form").reset();
    byId("trip-id").value = "";
    byId("trip-stops").innerHTML = "";
    byId("trip-heading").textContent = "Add a trip";
    stopRow({ kind: "loading", place: "" });
    stopRow({ kind: "unloading", place: "" });
    fillContractSelect(byId("trip-contract"));
  }

  function editTrip(t) {
    resetTrip();
    byId("trip-stops").innerHTML = "";
    byId("trip-heading").textContent = "Edit trip " + t.vehicle;
    byId("trip-id").value = t.id;
    byId("trip-contract").value = t.contractId;
    byId("trip-vehicle").value = t.vehicle;
    byId("trip-driver").value = t.driver;
    byId("trip-doc").value = t.document;
    t.stops.forEach(stopRow);
    showTab("trips");
    byId("trip-heading").scrollIntoView();
  }

  byId("add-stop").addEventListener("click", function () { stopRow({ kind: "unloading", place: "" }); });
  byId("trip-reset").addEventListener("click", resetTrip);
  byId("trip-form").addEventListener("submit", function (event) {
    event.preventDefault();
    var trip;
    try {
      trip = {
        id: byId("trip-id").value, contractId: byId("trip-contract").value, vehicle: byId("trip-vehicle").value,
        driver: byId("trip-driver").value, document: byId("trip-doc").value,
        stops: Array.prototype.map.call(byId("trip-stops").children, readStop)
      };
    } catch (err) { fail(err); return; }
    api("PUT", "api/trip", trip).then(function (saved) {
      flash("Trip " + saved.vehicle + " saved.", "ok");
      resetTrip();
      return load();
    }).catch(fail);
  });

  function renderTrips() {
    if (!byId("trip-stops").children.length) resetTrip(); else fillContractSelect(byId("trip-contract"));
    byId("trip-body").innerHTML = state.trips.length ? state.trips.slice().reverse().map(function (t) {
      var c = contractById(t.contractId);
      return "<tr><td><strong>" + esc(t.vehicle) + "</strong><br><span class=\"muted\">" + esc(t.driver) + "</span></td><td>" + esc(t.document) +
        "</td><td>" + esc(c ? c.party : "") + "</td><td>" + t.stops.map(function (s) { return esc(s.kind + " · " + s.place); }).join("<br>") +
        '</td><td class="actions"><button class="btn ghost" type="button" data-edit-trip="' + esc(t.id) + '">Edit</button> ' +
        '<button class="btn ghost" type="button" data-del-trip="' + esc(t.id) + '">Delete</button></td></tr>';
    }).join("") : '<tr><td colspan="5" class="empty">No trips yet.</td></tr>';
  }
  byId("trip-body").addEventListener("click", function (event) {
    var edit = event.target.getAttribute("data-edit-trip"), del = event.target.getAttribute("data-del-trip");
    if (edit) editTrip(tripById(edit));
    if (del && window.confirm("Delete this trip and its gate logs?")) {
      api("DELETE", "api/trip?id=" + encodeURIComponent(del)).then(function () { flash("Trip deleted.", "ok"); return load(); }).catch(fail);
    }
  });

  /* ---------- contracts ---------- */

  function fillContractSelect(select) {
    var keep = select.value;
    select.innerHTML = state.contracts.length ? state.contracts.map(function (c) {
      return '<option value="' + esc(c.id) + '">' + esc(c.party + (c.reference ? " — " + c.reference : "")) + "</option>";
    }).join("") : '<option value="">Add a contract first</option>';
    if (keep && contractById(keep)) select.value = keep;
  }

  function slabRow(slab) {
    var div = document.createElement("div");
    div.className = "row3 slabrow";
    div.innerHTML = '<div class="field"><label>Rate per unit</label><input type="text" inputmode="decimal" data-k="rate" required></div>' +
      '<div class="field"><label>Units this rate covers <span class="hint">0 = all remaining</span></label><input type="number" min="0" data-k="units" value="0"></div>' +
      '<div class="field"><label>&nbsp;</label><button class="btn ghost" type="button" data-remove>Remove</button></div>';
    div.querySelector('[data-k="rate"]').value = slab ? plain(slab.rate) : "";
    div.querySelector('[data-k="units"]').value = slab ? slab.units : 0;
    div.querySelector("[data-remove]").addEventListener("click", function () { div.remove(); });
    byId("c-slabs").appendChild(div);
  }

  function basisChanged() {
    var cal = byId("c-basis").value === "calendar_day";
    document.querySelectorAll(".elapsed-only").forEach(function (el) { el.hidden = cal; });
    document.querySelectorAll(".calendar-only").forEach(function (el) { el.hidden = !cal; });
  }
  byId("c-basis").addEventListener("change", basisChanged);

  function resetContract() {
    byId("contract-form").reset();
    byId("c-id").value = "";
    byId("c-slabs").innerHTML = "";
    byId("contract-heading").textContent = "Add a contract";
    slabRow(null);
    basisChanged();
  }

  function editContract(c) {
    resetContract();
    byId("contract-heading").textContent = "Edit contract with " + c.party;
    byId("c-id").value = c.id;
    byId("c-party").value = c.party;
    byId("c-partytax").value = c.partyTax;
    byId("c-address").value = c.address;
    byId("c-ref").value = c.reference;
    byId("c-currency").value = c.currency;
    byId("c-basis").value = c.basis;
    byId("c-clock").value = c.clockStart;
    byId("c-free-load").value = minToHours(c.freeLoadingMin);
    byId("c-free-unload").value = minToHours(c.freeUnloadingMin);
    byId("c-free-days").value = c.freeDays;
    byId("c-unit").value = c.unitMinutes;
    byId("c-grace").value = c.graceMinutes;
    byId("c-cap").value = c.capPerStop ? plain(c.capPerStop) : "";
    byId("c-late").value = c.lateForfeitMin;
    byId("c-window").value = c.claimWindowDays;
    byId("c-fence").value = c.geofenceM;
    byId("c-taxlabel").value = c.taxLabel;
    byId("c-tax").value = plain(c.taxBps);
    byId("c-slabs").innerHTML = "";
    c.slabs.forEach(slabRow);
    basisChanged();
    showTab("contracts");
    byId("contract-heading").scrollIntoView();
  }

  byId("add-slab").addEventListener("click", function () { slabRow(null); });
  byId("contract-reset").addEventListener("click", resetContract);
  byId("contract-form").addEventListener("submit", function (event) {
    event.preventDefault();
    var int = function (id) { return parseInt(byId(id).value || "0", 10) || 0; };
    var c;
    try {
      c = {
        id: byId("c-id").value, party: byId("c-party").value, partyTax: byId("c-partytax").value,
        address: byId("c-address").value, reference: byId("c-ref").value, currency: byId("c-currency").value,
        basis: byId("c-basis").value, clockStart: byId("c-clock").value,
        freeLoadingMin: hoursToMin(byId("c-free-load").value), freeUnloadingMin: hoursToMin(byId("c-free-unload").value),
        freeDays: int("c-free-days"), unitMinutes: int("c-unit"), graceMinutes: int("c-grace"),
        capPerStop: toMinor(byId("c-cap").value), lateForfeitMin: int("c-late"), claimWindowDays: int("c-window"),
        geofenceM: int("c-fence"), taxLabel: byId("c-taxlabel").value, taxBps: toBps(byId("c-tax").value),
        slabs: Array.prototype.map.call(byId("c-slabs").children, function (row, i, all) {
          return { rate: toMinor(row.querySelector('[data-k="rate"]').value),
            units: i === all.length - 1 ? 0 : parseInt(row.querySelector('[data-k="units"]').value || "0", 10) };
        })
      };
    } catch (err) { fail(err); return; }
    api("PUT", "api/contract", c).then(function (saved) {
      flash("Contract with " + saved.party + " saved.", "ok");
      resetContract();
      return load();
    }).catch(fail);
  });

  function terms(c) {
    var t = c.basis === "calendar_day" ? c.freeDays + " free day(s), per day after"
      : "free " + hm(c.freeLoadingMin) + " loading / " + hm(c.freeUnloadingMin) + " unloading, per " + hm(c.unitMinutes);
    if (c.clockStart === "later_of_appointment") t += "; clock from appointment if early";
    if (c.lateForfeitMin) t += "; none if over " + c.lateForfeitMin + " min late";
    if (c.claimWindowDays) t += "; claim within " + c.claimWindowDays + " days";
    return t;
  }
  function rates(c) {
    return c.slabs.map(function (s) { return money(s.rate, c.currency) + (s.units ? " × " + s.units : " after"); }).join(", ") +
      (c.capPerStop ? "; cap " + money(c.capPerStop, c.currency) : "");
  }

  function renderContracts() {
    if (!byId("c-slabs").children.length) resetContract();
    byId("contract-body").innerHTML = state.contracts.length ? state.contracts.map(function (c) {
      return "<tr><td><strong>" + esc(c.party) + '</strong><br><span class="muted">' + esc(c.reference) + "</span></td><td>" + esc(terms(c)) +
        "</td><td>" + esc(rates(c)) + '</td><td class="actions"><button class="btn ghost" type="button" data-edit-c="' + esc(c.id) + '">Edit</button> ' +
        '<button class="btn ghost" type="button" data-del-c="' + esc(c.id) + '">Delete</button></td></tr>';
    }).join("") : '<tr><td colspan="4" class="empty">No contracts yet. Start here: the free-time clause is what every claim rests on.</td></tr>';
  }
  byId("contract-body").addEventListener("click", function (event) {
    var edit = event.target.getAttribute("data-edit-c"), del = event.target.getAttribute("data-del-c");
    if (edit) editContract(contractById(edit));
    if (del && window.confirm("Delete this contract?")) {
      api("DELETE", "api/contract?id=" + encodeURIComponent(del)).then(function () { flash("Contract deleted.", "ok"); return load(); }).catch(fail);
    }
  });

  /* ---------- claims ---------- */

  function claimQuery() {
    return "contract=" + encodeURIComponent(byId("cl-contract").value) + "&from=" + encodeURIComponent(byId("cl-from").value) +
      "&to=" + encodeURIComponent(byId("cl-to").value);
  }
  function syncPrintLink() { byId("cl-print").href = "statement?" + claimQuery(); byId("cl-issue").disabled = true; }
  ["cl-contract", "cl-from", "cl-to"].forEach(function (id) { byId(id).addEventListener("change", syncPrintLink); });

  byId("claim-form").addEventListener("submit", function (event) {
    event.preventDefault();
    api("GET", "api/draft?" + claimQuery()).then(function (st) {
      var cur = st.contract.currency;
      byId("cl-issue").disabled = !st.lines.length;
      if (!st.lines.length) {
        byId("draft").innerHTML = '<p class="empty">Nothing unclaimed in that period: no stop for this party gated out past its free time, or every one is already on a claim.</p>';
        return;
      }
      var warn = "";
      if (st.weakProof) warn += '<p class="note">' + st.weakProof + " stop(s) rest on a typed time with no photo or position. Expect the customer to query them.</p>";
      if (st.pastWindow) warn += '<p class="note">' + st.pastWindow + " stop(s) gated out longer ago than the contract's claim window.</p>";
      byId("draft").innerHTML = warn + '<div class="tablewrap"><table class="breakdown"><thead><tr><th>Vehicle</th><th>Stop</th><th>In</th><th>Out</th><th class="num">Over free</th><th class="num">Amount</th><th>Proof</th></tr></thead><tbody>' +
        st.lines.map(function (l) {
          return "<tr><td>" + esc(l.vehicle) + "</td><td>" + esc(l.kind + " · " + l.place) + "</td><td>" + when(l.gateIn) + "</td><td>" + when(l.gateOut) +
            '</td><td class="num">' + (l.basis === "calendar_day" ? l.units + " day(s)" : hm(l.chargeableMin)) + '</td><td class="num">' + esc(money(l.amount, cur)) +
            '</td><td><span class="grade ' + esc(l.proof.grade) + '">' + esc(l.proof.grade) + "</span></td></tr>";
        }).join("") +
        '</tbody><tfoot><tr class="total"><td colspan="5">Subtotal</td><td class="num">' + esc(money(st.subtotal, cur)) + "</td><td></td></tr>" +
        (st.tax ? '<tr><td colspan="5">Tax</td><td class="num">' + esc(money(st.tax, cur)) + "</td><td></td></tr>" : "") +
        '<tr class="total"><td colspan="5">Total</td><td class="num">' + esc(money(st.total, cur)) + "</td><td></td></tr></tfoot></table></div>";
    }).catch(fail);
  });

  byId("cl-issue").addEventListener("click", function () {
    api("POST", "api/claims", { contractId: byId("cl-contract").value, from: byId("cl-from").value, to: byId("cl-to").value }).then(function (claim) {
      flash("Claim " + claim.id + " issued for " + money(claim.statement.total, claim.statement.contract.currency) + ". Its stops are now locked.", "ok");
      byId("draft").innerHTML = "";
      byId("cl-issue").disabled = true;
      return load();
    }).catch(fail);
  });

  var statusNames = { sent: "sent", part_settled: "part-settled", settled: "settled", rejected: "rejected", void: "void" };

  function renderClaims() {
    fillContractSelect(byId("cl-contract"));
    if (!byId("cl-from").value) {
      var d = new Date();
      byId("cl-from").value = isoLocal(new Date(d.getFullYear(), d.getMonth(), 1)).slice(0, 10);
      byId("cl-to").value = today();
    }
    syncPrintLink();
    byId("summary").innerHTML = state.summary.map(function (s) {
      return '<div class="c red"><div class="n">' + esc(money(s.unclaimed, s.currency)) + '</div><div class="l">owed, not claimed</div></div>' +
        '<div class="c amber"><div class="n">' + esc(money(s.outstanding, s.currency)) + '</div><div class="l">claimed, unpaid</div></div>' +
        '<div class="c green"><div class="n">' + esc(money(s.received, s.currency)) + '</div><div class="l">received</div></div>';
    }).join("");
    byId("claim-body").innerHTML = state.claims.length ? state.claims.slice().reverse().map(function (c) {
      var st = c.statement, cur = st.contract.currency, id = encodeURIComponent(c.id);
      var options = Object.keys(statusNames).map(function (k) {
        return '<option value="' + k + '"' + (k === c.status ? " selected" : "") + ">" + statusNames[k] + "</option>";
      }).join("");
      var locked = c.status === "void" ? " disabled" : "";
      return "<tr data-claim=\"" + esc(c.id) + "\"><td><strong>" + esc(c.id) + "</strong></td><td>" + esc(st.contract.party) + "</td><td>" + esc(st.from + " → " + st.to) +
        '</td><td class="num">' + esc(money(st.total, cur)) + '</td><td><select data-k="status" aria-label="Status"' + locked + ">" + options + "</select></td>" +
        '<td class="num"><input type="text" inputmode="decimal" data-k="received" aria-label="Received" value="' + esc(plain(c.received)) + '"' + locked + "></td>" +
        '<td class="actions"><button class="btn ghost" type="button" data-save-claim' + locked + '>Save</button> ' +
        '<a class="btn ghost" href="statement?claim=' + id + '" target="_blank" rel="noopener">Statement</a> ' +
        '<a class="btn ghost" href="api/claim.csv?claim=' + id + '">CSV</a> ' +
        '<a class="btn ghost" href="api/claim.txt?claim=' + id + '" target="_blank" rel="noopener">Message</a></td></tr>';
    }).join("") : '<tr><td colspan="7" class="empty">No claims raised yet.</td></tr>';
  }
  byId("claim-body").addEventListener("click", function (event) {
    if (!event.target.hasAttribute("data-save-claim")) return;
    var row = event.target.closest("tr");
    var received;
    try { received = toMinor(row.querySelector('[data-k="received"]').value); } catch (err) { fail(err); return; }
    var status = row.querySelector('[data-k="status"]').value;
    if (status === "void" && !window.confirm("Void this claim? Its stops become claimable again and the number is not reused.")) return;
    api("PUT", "api/claim", { id: row.getAttribute("data-claim"), status: status, received: received, note: "" })
      .then(function () { flash("Claim updated.", "ok"); return load(); }).catch(fail);
  });

  /* ---------- settings ---------- */

  function renderBusiness() {
    var b = state.business;
    byId("b-name").value = b.name; byId("b-tax").value = b.taxId; byId("b-address").value = b.address;
    byId("b-contact").value = b.contact; byId("b-prefix").value = b.prefix;
  }
  byId("biz-form").addEventListener("submit", function (event) {
    event.preventDefault();
    api("PUT", "api/business", {
      name: byId("b-name").value, taxId: byId("b-tax").value, address: byId("b-address").value,
      contact: byId("b-contact").value, prefix: byId("b-prefix").value
    }).then(function () { flash("Business details saved.", "ok"); return load(); }).catch(fail);
  });

  load();
  setInterval(function () {
    if (!byId("panel-board").hidden && document.visibilityState === "visible") load();
  }, 60000);
})();
