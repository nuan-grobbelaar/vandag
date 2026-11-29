/// <reference path="../pb_data/types.d.ts" />

// recurrence.pb.js — on the open→done edge of a recurring task, create the
// next occurrence with `due` advanced per `recurrence` and `assignee`
// advanced per `rotation` (design doc §4.3 Hook 2).
//
// Supported RRULE subset (pragmatic, not a full RFC 5545 engine — matches
// what the design doc scopes this to): FREQ=DAILY|WEEKLY|MONTHLY, optional
// INTERVAL, and BYDAY (weekly only). The client's `rrule` package is only
// used for date-preview in QuickAdd; this hook hand-rolls the arithmetic.
//
// This runs via $app.save(), not the HTTP API, so stamp.pb.js's
// onRecordCreateRequest hook does NOT fire for the new record — household
// (the task's space) and created_by are copied from the completed record directly instead.
//
// Every helper is nested INSIDE the onRecordAfterUpdateSuccess callback on
// purpose: PocketBase's goja VM doesn't keep this file's top-level
// declarations in scope for hook callbacks (proved by stamp.pb.js's earlier
// "isAppUser is not defined" and this file's own "parseRRule is not
// defined" — both were plain top-level `function`s the callback couldn't
// see). Nested function declarations are recreated fresh every time the
// outer callback runs, so they can't fall out of scope the same way.

onRecordAfterUpdateSuccess((e) => {
  const WEEKDAY_CODES = { SU: 0, MO: 1, TU: 2, WE: 3, TH: 4, FR: 5, SA: 6 };
  const DAY_MS = 24 * 60 * 60 * 1000;

  function parseRRule(rrule) {
    const parts = {};
    rrule.split(";").forEach((pair) => {
      const eq = pair.indexOf("=");
      if (eq === -1) return;
      parts[pair.slice(0, eq).trim().toUpperCase()] = pair.slice(eq + 1).trim();
    });
    return {
      freq: parts.FREQ,
      interval: parts.INTERVAL ? parseInt(parts.INTERVAL, 10) || 1 : 1,
      byday: parts.BYDAY ? parts.BYDAY.split(",").map((s) => s.trim().toUpperCase()) : null,
      bymonthday: parts.BYMONTHDAY ? parseInt(parts.BYMONTHDAY, 10) : null,
      // Space's UTC offset in minutes at creation time (§ client
      // QuickAdd.tsx) — goja has no Intl support (confirmed: typeof Intl
      // is "undefined"), so this hook can't resolve an IANA tz name itself.
      tzOffsetMin: parts.TZOFFSET !== undefined ? parseInt(parts.TZOFFSET, 10) || 0 : 0,
    };
  }

  function daysInMonth(year, monthIndex0) {
    return new Date(Date.UTC(year, monthIndex0 + 1, 0)).getUTCDate();
  }

  function computeNextDueMs(currentDueMs, freq, interval, byday, bymonthday) {
    if (freq === "DAILY") {
      return currentDueMs + interval * DAY_MS;
    }

    if (freq === "MONTHLY") {
      // Anchor on BYMONTHDAY (set once at creation, copied unchanged to
      // every occurrence) rather than the current due's day-of-month —
      // otherwise a short month (e.g. Feb) permanently drifts every later
      // occurrence onto the wrong day. Skip (not clamp) months that don't
      // have this day, per RFC 5545 BYMONTHDAY semantics — matches what
      // the client's `rrule` preview computes, so the preview shown at
      // creation doesn't lie.
      const cur = new Date(currentDueMs);
      const targetDay = bymonthday || cur.getUTCDate();
      let totalMonths = cur.getUTCFullYear() * 12 + cur.getUTCMonth() + interval;
      for (let guard = 0; guard < 60; guard++) {
        const targetYear = Math.floor(totalMonths / 12);
        const targetMonth = totalMonths % 12;
        if (targetDay <= daysInMonth(targetYear, targetMonth)) {
          const next = new Date(currentDueMs);
          next.setUTCFullYear(targetYear, targetMonth, targetDay);
          return next.getTime();
        }
        totalMonths += interval;
      }
      return currentDueMs; // shouldn't happen — targetDay always <= 31
    }

    // WEEKLY, no BYDAY: same weekday, `interval` weeks later.
    const targetDays = (byday || [])
      .map((code) => WEEKDAY_CODES[code])
      .filter((d) => d !== undefined);

    if (targetDays.length === 0) {
      return currentDueMs + interval * 7 * DAY_MS;
    }

    // WEEKLY with BYDAY: scan forward day-by-day for the next matching
    // weekday, honoring INTERVAL as "every Nth week from the week that
    // just completed" (a pragmatic reading, not strict RFC 5545 week
    // numbering).
    const current = new Date(currentDueMs);
    const anchorWeekStartMs = currentDueMs - current.getUTCDay() * DAY_MS;

    // The scan must reach the next matching week, up to `interval` weeks
    // away (a fixed 400-day cap missed it for INTERVAL >= 58).
    const scanDays = 7 * Math.abs(interval) + 7;
    for (let i = 1; i <= scanDays; i++) {
      const candidateMs = currentDueMs + i * DAY_MS;
      const weeksSinceAnchor = Math.floor((candidateMs - anchorWeekStartMs) / (7 * DAY_MS));
      if (weeksSinceAnchor % interval === 0 && targetDays.indexOf(new Date(candidateMs).getUTCDay()) !== -1) {
        return candidateMs;
      }
    }

    return currentDueMs + interval * 7 * DAY_MS; // shouldn't happen with valid BYDAY
  }

  // `assignee` is a multi relation (maxSelect 20 since multi-assign), so
  // record.get("assignee") returns an array of ids, not a string. Comparing
  // that array against rotation entries never matched, so every spawn fell
  // back to rotation[0] and rotating chores never rotated. A rotating chore
  // has a single assignee: take the first id.
  function nextAssigneeFor(rotation, currentAssignee) {
    if (!Array.isArray(rotation) || rotation.length === 0) return currentAssignee;
    let current = currentAssignee;
    if (current && typeof current !== "string" && current.length !== undefined) {
      current = current.length > 0 ? String(current[0]) : "";
    }
    const idx = rotation.indexOf(current);
    return idx === -1 ? rotation[0] : rotation[(idx + 1) % rotation.length];
  }

  // record.get() on a "json" field returns the raw undecoded bytes here
  // (a number array of char codes), not a parsed value — confirmed by
  // logging it directly: [91,34,116,...] decodes via String.fromCharCode
  // to the literal stored JSON text (e.g. '["id1","id2"]'). Relation/text/
  // date fields don't have this problem, only this json one.
  function getJsonField(record, key) {
    const raw = record.get(key);
    if (!Array.isArray(raw) || raw.length === 0) return raw;
    try {
      return JSON.parse(String.fromCharCode.apply(null, raw));
    } catch {
      return raw;
    }
  }

  const wasOpen = e.record.original().get("status") === "open";
  const isDone = e.record.get("status") === "done";
  const rrule = e.record.get("recurrence");
  const dueSet = !!e.record.get("due");

  if (wasOpen && isDone && rrule && dueSet) {
    try {
      const { freq, interval, byday, bymonthday, tzOffsetMin } = parseRRule(rrule);

      if (freq !== "DAILY" && freq !== "WEEKLY" && freq !== "MONTHLY") {
        throw new Error("unsupported FREQ: " + freq);
      }

      // Shift into "space-local-as-if-UTC" space before doing any
      // weekday/day-of-month math, then shift back at the end — the real
      // stored `due` is a UTC instant, but BYDAY/BYMONTHDAY must match the
      // space's own calendar day, not whatever day that UTC instant
      // happens to fall on (see the QuickAdd.tsx comment on floatingDtstart
      // for the concrete bug this fixes: TH selected + UTC+2 space
      // produced Friday occurrences).
      const tzOffsetMs = tzOffsetMin * 60 * 1000;
      const currentDueMs = e.record.getDateTime("due").unix() * 1000;
      const localDueMs = currentDueMs + tzOffsetMs;
      const nextLocalMs = computeNextDueMs(localDueMs, freq, interval, byday, bymonthday);
      const nextDueMs = nextLocalMs - tzOffsetMs;
      const rotation = getJsonField(e.record, "rotation") || [];
      const nextAssignee = nextAssigneeFor(rotation, e.record.get("assignee"));

      // Idempotence guard: done -> undo -> done fires this edge again and
      // would spawn a duplicate next occurrence. Skip if the series already
      // has ANY task (open or done) with a `due` later than this task's own.
      // Not an exact-due match on purpose: that misses a next occurrence the
      // user has since moved, and ignores further occurrences down the chain.
      // Not filtered by status: an already-completed later occurrence must
      // also block a re-spawn. The normal chain still works: when B (spawned
      // from A) is completed, nothing in the series is later than B.
      // A deleted next occurrence WILL respawn on re-completion; that is
      // intended: deleting the next one and re-completing means "I want the
      // next one". `due` is bound in PocketBase's stored datetime format
      // ("YYYY-MM-DD HH:MM:SS.mmmZ"), compared as datetimes.
      const seriesId = e.record.get("series_id");
      const curDueStored = new Date(currentDueMs).toISOString().replace("T", " ");
      if (seriesId) {
        const later = $app.findRecordsByFilter(
          "vandag_tasks",
          "series_id = {:sid} && household = {:hh} && due > {:cur}",
          "",
          1,
          0,
          { sid: seriesId, hh: e.record.get("household"), cur: curDueStored }
        );
        if (later.length > 0) {
          e.next();
          return;
        }
      }

      const collection = $app.findCollectionByNameOrId("vandag_tasks");
      const next = new Record(collection);
      next.set("household", e.record.get("household"));
      next.set("title", e.record.get("title"));
      next.set("notes", e.record.get("notes"));
      next.set("assignee", nextAssignee);
      next.set("created_by", e.record.get("created_by"));
      next.set("due", new Date(nextDueMs).toISOString());
      next.set("all_day", e.record.get("all_day"));
      next.set("type", e.record.get("type"));
      next.set("status", "open");
      next.set("recurrence", rrule);
      next.set("series_id", e.record.get("series_id"));
      next.set("rotation", rotation);
      next.set("source", e.record.get("source"));

      $app.save(next);
    } catch (err) {
      console.log("recurrence.pb.js: failed to generate next occurrence for", e.record.id, String(err));
    }
  }

  e.next();
}, "vandag_tasks");
