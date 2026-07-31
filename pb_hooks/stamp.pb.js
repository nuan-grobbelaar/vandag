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
//
// No shared top-level helper here on purpose: PocketBase's goja VM doesn't
// keep a plain top-level `function` declared in this file in scope for the
// onRecordCreateRequest callbacks below (goja loads/registers each hook
// file's callbacks independently), so the auth-collection check is
// inlined in both callbacks instead of factored into a helper.

onRecordCreateRequest((e) => {
  console.log(
    "stamp.pb.js debug: auth =",
    e.auth ? e.auth.collection().name + ":" + e.auth.id : "none",
    "household on auth =",
    e.auth ? e.auth.get("household") : "n/a"
  );

  if (e.auth && e.auth.collection().name === "users") {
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
  if (e.auth && e.auth.collection().name === "users") {
    e.record.set("household", e.auth.get("household"));
  }

  e.next();
}, "vandag_members");
