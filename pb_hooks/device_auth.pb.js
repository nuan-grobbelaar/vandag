/// <reference path="../pb_data/types.d.ts" />

// device_auth.pb.js — device-code sign-in (RFC 8628 style) for the TUI
// (docs/tui-design.md §9). Four routes under /api/vandag/device/:
//
//   POST start   (no auth)    TUI asks for a device_code + user_code
//   POST token   (no auth)    TUI polls; on approval gets a FRESH auth token
//   GET  lookup  (users auth) /link page shows who is asking
//   POST approve (users auth) /link page approves or denies
//
// Security invariants (§9.1) enforced here:
//   - the token is minted with record.newAuthToken(); nothing is copied
//   - only sha256(device_code) is stored; the collection has null API rules
//   - rows live <= 600 s, are deleted when the token is handed out, and
//     expired rows are deleted when found and swept on every /start
//   - verification_uri comes from VANDAG_WEB_URL / settings.meta.appURL,
//     never from the request's Host header
//
// Every callback is fully self-contained on purpose: PocketBase's goja VM
// doesn't keep file-level declarations in scope for route callbacks (see
// stamp.pb.js / recurrence.pb.js), so the small constants and helpers are
// repeated inside each callback instead of shared.

routerAdd("POST", "/api/vandag/device/start", (e) => {
  const COLLECTION = "vandag_device_codes";
  const ALPHABET = "BCDFGHJKLMNPQRSTVWXZ";
  const TTL_MS = 600 * 1000;
  const INTERVAL = 5;
  const fmt = (ms) => new Date(ms).toISOString().replace("T", " ");

  const body = e.requestInfo().body || {};
  const rawName = body.device_name;
  const deviceName = typeof rawName === "string" ? rawName.trim() : "";
  if (deviceName.length === 0 || deviceName.length > 64) {
    return e.json(400, { error: "invalid_request" });
  }

  // Server-configured base URL only. Never e.request.host / Host header.
  let base = $os.getenv("VANDAG_WEB_URL") || $app.settings().meta.appURL || "";
  base = String(base).trim().replace(/\/+$/, "");
  if (!base) {
    return e.json(500, { error: "server_misconfigured" });
  }

  const now = Date.now();

  // Sweep expired rows.
  const stale = $app.findAllRecords(
    COLLECTION,
    $dbx.exp("expires_at < {:now}", { now: fmt(now) })
  );
  stale.forEach((r) => {
    try {
      $app.delete(r);
    } catch (err) {
      // already gone (concurrent sweep) — fine
    }
  });

  const deviceCode = $security.randomString(43);

  // Unique user code; regenerate on collision.
  let userCode = "";
  for (let i = 0; i < 20; i++) {
    const raw = $security.randomStringWithAlphabet(8, ALPHABET);
    const candidate = raw.slice(0, 4) + "-" + raw.slice(4);
    try {
      $app.findFirstRecordByData(COLLECTION, "user_code", candidate);
    } catch (err) {
      userCode = candidate; // not found -> free
      break;
    }
  }
  if (!userCode) {
    return e.json(500, { error: "server_error" });
  }

  const collection = $app.findCollectionByNameOrId(COLLECTION);
  const row = new Record(collection);
  row.set("device_code_hash", $security.sha256(deviceCode));
  row.set("user_code", userCode);
  row.set("device_name", deviceName);
  row.set("status", "pending");
  row.set("expires_at", fmt(now + TTL_MS));
  $app.save(row);

  return e.json(200, {
    device_code: deviceCode,
    user_code: userCode,
    verification_uri: base + "/link",
    verification_uri_complete: base + "/link?code=" + userCode,
    expires_in: TTL_MS / 1000,
    interval: INTERVAL,
  });
});

routerAdd("POST", "/api/vandag/device/token", (e) => {
  const COLLECTION = "vandag_device_codes";
  const INTERVAL_MS = 5 * 1000;
  const fmt = (ms) => new Date(ms).toISOString().replace("T", " ");
  const parse = (s) => Date.parse(String(s).replace(" ", "T"));

  const body = e.requestInfo().body || {};
  const deviceCode = body.device_code;
  if (typeof deviceCode !== "string" || deviceCode.length === 0) {
    return e.json(400, { error: "invalid_grant" });
  }

  let row;
  try {
    row = $app.findFirstRecordByData(
      COLLECTION,
      "device_code_hash",
      $security.sha256(deviceCode)
    );
  } catch (err) {
    return e.json(400, { error: "invalid_grant" });
  }

  const now = Date.now();

  if (parse(row.getString("expires_at")) <= now) {
    try {
      $app.delete(row);
    } catch (err) {}
    return e.json(400, { error: "expired_token" });
  }

  // slow_down: polled again inside the interval. Every poll (including a
  // slow_down one) moves last_poll_at, so a client that keeps hammering stays
  // throttled.
  const lastPollRaw = row.getString("last_poll_at");
  const tooFast =
    lastPollRaw !== "" && now - parse(lastPollRaw) < INTERVAL_MS;
  row.set("last_poll_at", fmt(now));
  $app.save(row);
  if (tooFast) {
    return e.json(400, { error: "slow_down" });
  }

  const status = row.getString("status");

  if (status === "denied") {
    $app.delete(row);
    return e.json(400, { error: "access_denied" });
  }

  if (status !== "approved") {
    return e.json(400, { error: "authorization_pending" });
  }

  // Approved. Delete first so the token is handed out at most once, even
  // under concurrent polls: only the request whose delete succeeds proceeds.
  let user;
  try {
    user = $app.findRecordById("users", row.getString("user"));
  } catch (err) {
    try {
      $app.delete(row);
    } catch (e2) {}
    return e.json(400, { error: "invalid_grant" });
  }
  try {
    $app.delete(row);
  } catch (err) {
    return e.json(400, { error: "invalid_grant" });
  }

  // Fresh token for the approving user (PocketBase's usual auth response:
  // {token, record}). Never a copy of the web session's token.
  return $apis.recordAuthResponse(e, user, "deviceCode");
});

routerAdd(
  "GET",
  "/api/vandag/device/lookup",
  (e) => {
    const COLLECTION = "vandag_device_codes";
    const ALPHABET = "BCDFGHJKLMNPQRSTVWXZ";
    const parse = (s) => Date.parse(String(s).replace(" ", "T"));

    // Normalise: uppercase, drop non-alphabet chars, reinsert dash.
    const input = String(e.request.url.query().get("code") || "");
    const clean = input
      .toUpperCase()
      .split("")
      .filter((c) => ALPHABET.indexOf(c) !== -1)
      .join("");
    if (clean.length !== 8) {
      return e.json(404, { error: "not_found" });
    }
    const code = clean.slice(0, 4) + "-" + clean.slice(4);

    let row;
    try {
      row = $app.findFirstRecordByData(COLLECTION, "user_code", code);
    } catch (err) {
      return e.json(404, { error: "not_found" });
    }

    if (parse(row.getString("expires_at")) <= Date.now()) {
      try {
        $app.delete(row);
      } catch (err) {}
      return e.json(404, { error: "not_found" });
    }
    if (row.getString("status") !== "pending") {
      return e.json(404, { error: "not_found" });
    }

    return e.json(200, {
      device_name: row.getString("device_name"),
      user_code: row.getString("user_code"),
      expires_at: row.getString("expires_at"),
    });
  },
  $apis.requireAuth("users")
);

routerAdd(
  "POST",
  "/api/vandag/device/approve",
  (e) => {
    const COLLECTION = "vandag_device_codes";
    const ALPHABET = "BCDFGHJKLMNPQRSTVWXZ";
    const parse = (s) => Date.parse(String(s).replace(" ", "T"));

    const body = e.requestInfo().body || {};
    if (typeof body.approve !== "boolean") {
      return e.json(400, { error: "invalid_request" });
    }

    const clean = String(body.user_code || "")
      .toUpperCase()
      .split("")
      .filter((c) => ALPHABET.indexOf(c) !== -1)
      .join("");
    if (clean.length !== 8) {
      return e.json(404, { error: "not_found" });
    }
    const code = clean.slice(0, 4) + "-" + clean.slice(4);

    let row;
    try {
      row = $app.findFirstRecordByData(COLLECTION, "user_code", code);
    } catch (err) {
      return e.json(404, { error: "not_found" });
    }

    if (parse(row.getString("expires_at")) <= Date.now()) {
      try {
        $app.delete(row);
      } catch (err) {}
      return e.json(404, { error: "not_found" });
    }
    if (row.getString("status") !== "pending") {
      return e.json(404, { error: "not_found" });
    }

    if (body.approve) {
      row.set("status", "approved");
      row.set("user", e.auth.id);
    } else {
      row.set("status", "denied");
    }
    $app.save(row);

    return e.json(200, {});
  },
  $apis.requireAuth("users")
);
