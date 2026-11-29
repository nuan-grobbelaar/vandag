/// <reference path="../pb_data/types.d.ts" />

// stamp.pb.js — force `household` (the task's space) + `created_by` on task create from the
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
// owner sets these by hand when provisioning a space/member pair.
//
// Several spaces per account (docs/tui-design.md §11.9): a user can have a
// member in more than one space (stored as vandag_households records; tasks and
// members point at one through `household`). A client may then send `household`; it is
// accepted only if the caller has a member in it, and created_by is the
// caller's member IN THAT space. With none sent: one membership behaves as
// before, several are refused. Assignees (and rotation entries) must be members
// of the task's space. Updates may not move a task to another space,
// and members may not be re-pointed at another space or user.
//
// No shared top-level helper on purpose: PocketBase's goja VM runs each hook
// callback in an isolated scope that can't close over file-level function
// declarations (an earlier "isAppUser is not defined" proved this), so the
// logic is inlined in the callback.

onRecordCreateRequest((e) => {
  if (e.auth && e.auth.collection().name === "users") {
    const members = $app.findRecordsByFilter(
      "vandag_members",
      "user = {:userId}",
      "",
      0,
      0,
      { userId: e.auth.id }
    );
    const sent = String(e.record.get("household") || "");
    let member = null;
    if (sent) {
      member = members.find((m) => m.get("household") === sent) || null;
      if (!member) {
        throw new ForbiddenError("You are not a member of that space.");
      }
    } else if (members.length === 1) {
      member = members[0];
    } else if (members.length === 0) {
      // No member linked to this login — can't derive the tenant, so reject
      // rather than let an untenanted task through.
      throw new BadRequestError("No member profile linked to this account.");
    } else {
      throw new BadRequestError(
        "This account belongs to several spaces: choose one by sending `household`."
      );
    }
    e.record.set("household", member.get("household"));
    e.record.set("created_by", member.id);

    // Assignees and rotation entries must belong to this space.
    const hh = member.get("household");
    const inSpace = (id) => {
      try {
        return $app.findRecordById("vandag_members", String(id)).get("household") === hh;
      } catch (err) {
        return false;
      }
    };
    // record.get() on a json field is raw bytes here (see recurrence.pb.js).
    const jsonOf = (record, key) => {
      const raw = record.get(key);
      if (!Array.isArray(raw) || raw.length === 0) return raw;
      try {
        return JSON.parse(String.fromCharCode.apply(null, raw));
      } catch (err) {
        return raw;
      }
    };
    const empty = (v) => v === null || v === undefined || v === "" || (Array.isArray(v) && v.length === 0);
    const rotation = jsonOf(e.record, "rotation");
    const completedBy = jsonOf(e.record, "completed_by");
    if (!e.record.getStringSlice("assignee").every(inSpace)) {
      throw new BadRequestError("Assignee is not a member of this space.");
    }
    // rotation: null or an array of member ids; completed_by: null or an array
    // of {member, done_at} (the shapes the web and the TUI write).
    if (!empty(rotation) && !(Array.isArray(rotation) && rotation.every((id) => typeof id === "string" && inSpace(id)))) {
      throw new BadRequestError("Rotation contains a member of another space.");
    }
    if (
      !empty(completedBy) &&
      !(Array.isArray(completedBy) &&
        completedBy.every((c) => c && typeof c === "object" && typeof c.member === "string" && inSpace(c.member)))
    ) {
      throw new BadRequestError("completed_by contains a member of another space.");
    }
  }

  e.next();
}, "vandag_tasks");

onRecordUpdateRequest((e) => {
  if (e.auth && e.auth.collection().name === "users") {
    const orig = e.record.original();
    const hh = orig.get("household");
    if (e.record.get("household") !== hh) {
      throw new BadRequestError("A task cannot be moved to another space.");
    }
    const inSpace = (id) => {
      try {
        return $app.findRecordById("vandag_members", String(id)).get("household") === hh;
      } catch (err) {
        return false;
      }
    };
    const jsonOf = (record, key) => {
      const raw = record.get(key);
      if (!Array.isArray(raw) || raw.length === 0) return raw;
      try {
        return JSON.parse(String.fromCharCode.apply(null, raw));
      } catch (err) {
        return raw;
      }
    };
    const empty = (v) => v === null || v === undefined || v === "" || (Array.isArray(v) && v.length === 0);
    // Only ids that are new compared with the stored record are checked, so an
    // old record that already holds a bad id can still be edited.
    const oldAssignees = orig.getStringSlice("assignee");
    const added = e.record.getStringSlice("assignee").filter((id) => oldAssignees.indexOf(id) === -1);
    if (!added.every(inSpace)) {
      throw new BadRequestError("Assignee is not a member of this space.");
    }
    const cb = e.record.get("created_by");
    if (cb && cb !== orig.get("created_by") && !inSpace(cb)) {
      throw new BadRequestError("created_by is not a member of this space.");
    }
    const oldRot = jsonOf(orig, "rotation");
    const newRot = jsonOf(e.record, "rotation");
    if (JSON.stringify(newRot) !== JSON.stringify(oldRot) && !empty(newRot)) {
      const known = Array.isArray(oldRot) ? oldRot : [];
      if (!Array.isArray(newRot) || !newRot.every((id) => typeof id === "string" && (known.indexOf(id) !== -1 || inSpace(id)))) {
        throw new BadRequestError("Rotation contains a member of another space.");
      }
    }
    const oldDone = jsonOf(orig, "completed_by");
    const newDone = jsonOf(e.record, "completed_by");
    if (JSON.stringify(newDone) !== JSON.stringify(oldDone) && !empty(newDone)) {
      const known = (Array.isArray(oldDone) ? oldDone : []).map((c) => c && c.member);
      if (
        !Array.isArray(newDone) ||
        !newDone.every((c) => c && typeof c === "object" && typeof c.member === "string" && (known.indexOf(c.member) !== -1 || inSpace(c.member)))
      ) {
        throw new BadRequestError("completed_by contains a member of another space.");
      }
    }
  }

  e.next();
}, "vandag_tasks");

onRecordUpdateRequest((e) => {
  if (e.auth && e.auth.collection().name === "users") {
    const orig = e.record.original();
    if (
      e.record.get("household") !== orig.get("household") ||
      e.record.get("user") !== orig.get("user")
    ) {
      throw new BadRequestError("A member's space and user cannot be changed.");
    }
  }

  e.next();
}, "vandag_members");
