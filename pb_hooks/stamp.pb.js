/// <reference path="../pb_data/types.d.ts" />

// stamp.pb.js — force `household` + `created_by` on task create from the
// authenticated user, ignoring whatever the client sent (design doc §4.3
// Hook 1). This is what makes tenancy tamper-proof: the create rule stays a
// bare auth check because these two fields can never come from the client.
//
// The tenant key lives on `vandag_members`, NOT on the `users` auth record
// (the design doc §4.0b assumed `users.household`, but the actual schema
// keeps `household` on the member). So we resolve the caller's member once
// and read both from it: household = member.household, created_by = member.id.
//
// Admin UI creates (superuser auth, or no auth at all) are left alone — the
// owner sets these by hand when provisioning a household/member pair.
//
// No shared top-level helper on purpose: PocketBase's goja VM runs each hook
// callback in an isolated scope that can't close over file-level function
// declarations (an earlier "isAppUser is not defined" proved this), so the
// logic is inlined in the callback.

onRecordCreateRequest((e) => {
  if (e.auth && e.auth.collection().name === "users") {
    try {
      const member = $app.findFirstRecordByFilter(
        "vandag_members",
        "user = {:userId}",
        { userId: e.auth.id }
      );
      e.record.set("household", member.get("household"));
      e.record.set("created_by", member.id);
    } catch (err) {
      // No member linked to this login — can't derive the tenant, so reject
      // rather than let an untenanted task through.
      throw new BadRequestError("No member profile linked to this account.");
    }
  }

  e.next();
}, "vandag_tasks");
