/// <reference path="../pb_data/types.d.ts" />

// spaces.pb.js — create a space plus the caller's member in one
// transaction (docs/tui-design.md §11.9.3). Users have no create rule on
// vandag_households / vandag_members, so this route is how a signed-in user
// starts another space (a solo "work" next to the shared "home"). A space is
// stored as a vandag_households record; members point at it via `household`.
//
//   POST /api/vandag/spaces  (users auth)
//   body {name, timezone, member_name, color?} -> {space, member}
//
// Self-contained on purpose (no shared top-level helpers: see stamp.pb.js).

routerAdd(
  "POST",
  "/api/vandag/spaces",
  (e) => {
    const MAX_SPACES = 10;
    const CONTROL = /[\u0000-\u001f\u007f-\u009f]/;
    // goja has no Intl and exposes no zone database, so the IANA name is only
    // checked by shape: UTC, or Area/Location(/Sub), no dots.
    const ZONE = /^(UTC|[A-Z][A-Za-z_]*(\/[A-Za-z0-9_+-]+){1,2})$/;
    const fail = (code, message) => e.json(400, { error: code, message: message });
    const text = (v) => (typeof v === "string" ? v.trim() : "");

    const body = e.requestInfo().body || {};
    const name = text(body.name);
    if (name.length === 0 || name.length > 64 || CONTROL.test(name)) {
      return fail("invalid_name", "name must be 1 to 64 characters");
    }
    const timezone = typeof body.timezone === "string" ? body.timezone : "";
    if (timezone.length > 64 || !ZONE.test(timezone)) {
      return fail("invalid_timezone", "timezone must be an IANA name such as Europe/London");
    }
    const memberName = text(body.member_name);
    if (memberName.length === 0 || memberName.length > 64 || CONTROL.test(memberName)) {
      return fail("invalid_member_name", "member_name must be 1 to 64 characters");
    }
    let color = "";
    if (body.color !== undefined && body.color !== null && body.color !== "") {
      if (typeof body.color !== "string" || !/^#[0-9a-fA-F]{6}$/.test(body.color)) {
        return fail("invalid_color", "color must look like #1a2b3c");
      }
      color = body.color;
    }

    let space = null;
    let member = null;
    let tooMany = false;
    $app.runInTransaction((txApp) => {
      const mine = txApp.findRecordsByFilter(
        "vandag_members",
        "user = {:u}",
        "",
        0,
        0,
        { u: e.auth.id }
      );
      if (mine.length >= MAX_SPACES) {
        tooMany = true;
        return;
      }
      space = new Record(txApp.findCollectionByNameOrId("vandag_households"));
      space.set("name", name);
      space.set("timezone", timezone);
      txApp.save(space);

      member = new Record(txApp.findCollectionByNameOrId("vandag_members"));
      member.set("household", space.id);
      member.set("user", e.auth.id);
      member.set("name", memberName);
      member.set("initial", Array.from(memberName)[0].toUpperCase());
      member.set("role", "adult");
      member.set("sort", 1);
      if (color) member.set("color", color);
      txApp.save(member);
    });
    if (tooMany) {
      return fail("too_many_spaces", "an account can have at most " + MAX_SPACES + " spaces");
    }
    return e.json(200, { space: space, member: member });
  },
  $apis.requireAuth("users")
);
