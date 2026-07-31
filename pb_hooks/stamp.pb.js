/// <reference path="../pb_data/types.d.ts" />

// stamp.pb.js — force `household` (+ `created_by` on tasks) from the
// authenticated user on create, ignoring whatever the client sent (design
// doc §4.3 Hook 1). This is what makes tenancy tamper-proof: the create
// rule stays a bare auth check because these two fields can never come
// from the client.
//
// Admin UI creates (superuser auth, or no auth at all) are left alone —
// the owner sets household/created_by by hand when provisioning a
// household/member pair, and there's no `users.household` to derive from
// for a superuser token.

function isAppUser(e) {
  return !!e.auth && e.auth.collection().name === "users";
}

onRecordCreateRequest((e) => {
  if (isAppUser(e)) {
    e.record.set("household", e.auth.get("household"));

    try {
      const creator = $app.findFirstRecordByFilter(
        "vandag_members",
        "user = {:userId}",
        { userId: e.auth.id }
      );
      e.record.set("created_by", creator.id);
    } catch (err) {
      console.log("stamp.pb.js: no vandag_members record for user", e.auth.id, err);
    }
  }

  e.next();
}, "vandag_tasks");

onRecordCreateRequest((e) => {
  if (isAppUser(e)) {
    e.record.set("household", e.auth.get("household"));
  }

  e.next();
}, "vandag_members");
