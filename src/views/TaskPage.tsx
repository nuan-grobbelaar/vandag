import { useMemo, useState, type FormEvent } from 'react';
import { useNavigate, useParams } from 'react-router-dom';
import { ClientResponseError } from 'pocketbase';
import { fromZonedTime } from 'date-fns-tz';
import Markdown from 'markdown-to-jsx';
import { useAuth } from '../auth/AuthContext';
import { useMembers } from '../data/useMembers';
import { useTasks } from '../data/useTasks';
import { updateTask, deleteTask, toggleTaskDoneFor } from '../data/mutations';
import { useToast } from '../data/ToastContext';
import { usePendingTaskOps } from '../data/WriteQueueContext';
import { discardRecord } from '../data/drain';
import { formatTaskDueDateTime, daysOverdueFor, isTaskDoneFor, taskDateParts } from '../data/dayBucketing';
import { MARKDOWN_OPTIONS } from './markdownOptions';

function describeError(err: ClientResponseError): string {
  const fieldErrors = Object.entries(err.response?.data ?? {}) as [string, { message?: string }][];
  if (fieldErrors.length > 0) {
    return fieldErrors.map(([field, e]) => `${field}: ${e.message ?? 'invalid'}`).join(', ');
  }
  return err.message || 'Could not save the task.';
}

type Mode = 'view' | 'edit';

// Task detail: reached by tapping any task row. Opens read-only (view mode)
// by default; "Edit task" switches to the form, "Cancel"/a successful save
// switch back — the form never navigates away on its own.
export function TaskPage() {
  const { taskId } = useParams<{ taskId: string }>();
  const navigate = useNavigate();
  const { householdTimezone, me } = useAuth();
  const { members } = useMembers();
  const { tasks, loading } = useTasks();
  const { attempt, notify } = useToast();
  const stuck = usePendingTaskOps().stuck.has(taskId ?? '');

  const task = tasks.find((t) => t.id === taskId);
  const tz = householdTimezone ?? 'UTC';

  const [mode, setMode] = useState<Mode>('view');
  const [title, setTitle] = useState('');
  const [notes, setNotes] = useState('');
  const [assignee, setAssignee] = useState<string[]>([]);
  const [date, setDate] = useState('');
  const [time, setTime] = useState('');

  const [notesPreview, setNotesPreview] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [confirmingDelete, setConfirmingDelete] = useState(false);
  const [deleting, setDeleting] = useState(false);

  const due = useMemo(() => {
    if (!date) return null;
    const hasTime = date && time;
    return fromZonedTime(`${date}T${hasTime ? time : '00:00'}`, tz);
  }, [date, time, tz]);

  if (loading) {
    return <div className="p-[18px] text-sm font-bold text-ink/40">Loading…</div>;
  }

  if (!task) {
    return <div className="p-[18px] text-sm font-bold text-ink/40">Task not found.</div>;
  }

  // Pulls fresh values from the current record — used both when entering
  // edit mode and on Cancel, so a cancel always reverts to what's actually
  // saved rather than whatever was last typed.
  function loadFieldsFromTask() {
    if (!task) return;
    setTitle(task.title);
    setNotes(task.notes ?? '');
    setAssignee(task.assignee);
    const parts = taskDateParts(task, tz);
    setDate(parts.date);
    setTime(parts.time);
    setNotesPreview(false);
    setError(null);
  }

  function enterEdit() {
    loadFieldsFromTask();
    setMode('edit');
  }

  function cancelEdit() {
    setError(null);
    setMode('view');
  }

  function toggleAssignee(memberId: string) {
    setAssignee((prev) => (prev.includes(memberId) ? prev.filter((id) => id !== memberId) : [...prev, memberId]));
  }

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    if (!title.trim() || !task) return;

    setSubmitting(true);
    setError(null);
    try {
      // Send due/all_day only when the date, time or all-day flag changed, so a
      // title-only edit never rewrites the stored due (e.g. an all-day task
      // stored at UTC midnight must not shift a day in a zone behind UTC).
      const orig = taskDateParts(task, tz);
      const dueChanged = date !== orig.date || time !== orig.time;
      const result = await updateTask(task.id, {
        title: title.trim(),
        notes: notes.trim() || undefined,
        assignee,
        ...(dueChanged ? { due: due ? due.toISOString() : null, all_day: date ? !time : undefined } : {}),
      }, task.title);
      if (result === null) notify('Will save once back online');
      setMode('view');
    } catch (err) {
      setError(err instanceof ClientResponseError ? describeError(err) : 'Could not save the task.');
    } finally {
      setSubmitting(false);
    }
  }

  async function handleDelete() {
    if (!task) return;
    setDeleting(true);
    setError(null);
    try {
      const deletedNow = await deleteTask(task.id, task.title);
      if (!deletedNow) notify('Will delete once back online');
      navigate(-1);
    } catch (err) {
      setError(err instanceof ClientResponseError ? describeError(err) : 'Could not delete the task.');
      setDeleting(false);
      setConfirmingDelete(false);
    }
  }

  if (mode === 'view') {
    const viewerId = me?.id ?? '';
    const done = isTaskDoneFor(task, viewerId);
    // Everyone can toggle a single-assignee/unassigned task (unchanged,
    // matches the household's "everyone can do everything" trust model).
    // A multi-assign task can only be toggled by an actual assignee — a
    // creator just watching, or anyone else, gets a read-only checkbox.
    const canToggle = task.assignee.length <= 1 || (!!me && task.assignee.includes(me.id));
    const isMultiAssign = task.assignee.length > 1;
    const assigneeNames =
      task.assignee.length > 0
        ? task.assignee.map((id) => members.find((m) => m.id === id)?.name ?? '?').join(', ')
        : 'Inbox (unassigned)';
    const dueText = task.due ? formatTaskDueDateTime(task, tz) : 'No date';
    const lateDays = !done ? daysOverdueFor(task, tz) : 0;
    const showBreakdown = isMultiAssign && !!me && me.id === task.created_by;

    return (
      <div className="flex flex-col gap-4 p-[18px]">
        {stuck && (
          <p className="flex items-center justify-between gap-2 border-2 border-ink bg-paper px-3 py-2 text-[12px] font-bold text-danger">
            <span>Changes not synced — server keeps refusing.</span>
            <button
              type="button"
              onClick={() => void discardRecord(task.id)}
              className="border-2 border-ink bg-ink px-2 py-1 text-[11px] font-extrabold uppercase text-accent"
            >
              Discard
            </button>
          </p>
        )}
        {task.recurrence && (
          <p className="border-2 border-ink bg-paper px-3 py-2 text-[11px] font-extrabold uppercase tracking-wide text-ink/50">
            Part of a recurring series
          </p>
        )}

        <div className="flex items-start justify-between gap-2">
          <h2 className={`text-xl font-extrabold ${done ? 'text-ink/30 line-through' : 'text-ink'}`}>
            {task.title}
          </h2>
          <button
            type="button"
            disabled={!canToggle}
            onClick={() => attempt(() => toggleTaskDoneFor(task, viewerId, !done), 'Could not update task')}
            aria-label={done ? 'Mark not done' : 'Mark done'}
            className="flex h-7 w-7 shrink-0 items-center justify-center disabled:opacity-40"
          >
            {done ? (
              <span className="flex h-6 w-6 items-center justify-center bg-ink text-xs font-bold text-white">
                X
              </span>
            ) : (
              <span className="h-6 w-6 border-2 border-ink" />
            )}
          </button>
        </div>

        <div className="flex flex-col gap-2 border-2 border-ink p-3 text-[15px] font-bold text-ink">
          <div className="flex items-center justify-between gap-2">
            <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">Due</span>
            <span className={lateDays > 0 ? 'text-danger' : ''}>
              {dueText}
              {lateDays > 0 && <span className="ml-1 text-xs font-extrabold text-danger">({lateDays}D late)</span>}
            </span>
          </div>
          <div className="flex items-center justify-between gap-2">
            <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">Assigned to</span>
            <span>{assigneeNames}</span>
          </div>
        </div>

        {showBreakdown && (
          <div className="flex flex-col gap-1">
            <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">Completion</span>
            <div className="border-2 border-ink">
              {task.assignee.map((id) => {
                const name = members.find((m) => m.id === id)?.name ?? '?';
                const memberDone = (task.completed_by ?? []).some((c) => c.member === id);
                return (
                  <div
                    key={id}
                    className="flex items-center justify-between border-b-2 border-ink px-3 py-2 text-[13px] font-bold text-ink last:border-b-0"
                  >
                    <span>{name}</span>
                    <span className={memberDone ? 'text-ink' : 'text-ink/40'}>
                      {memberDone ? 'Done' : 'Not yet'}
                    </span>
                  </div>
                );
              })}
            </div>
          </div>
        )}

        <div className="flex flex-col gap-1">
          <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">Notes</span>
          <div className="min-h-[48px] border-2 border-ink bg-paper px-3 py-2 text-[15px] text-ink">
            {task.notes?.trim() ? (
              <Markdown options={MARKDOWN_OPTIONS}>{task.notes}</Markdown>
            ) : (
              <span className="text-ink/40">No notes.</span>
            )}
          </div>
        </div>

        {error && <p className="text-[13px] font-bold text-danger">{error}</p>}

        <button
          type="button"
          onClick={enterEdit}
          className="border-2 border-ink bg-ink py-3 text-[15px] font-extrabold uppercase tracking-wide text-accent"
        >
          Edit task
        </button>

        {confirmingDelete ? (
          <div className="flex gap-3">
            <button
              type="button"
              disabled={deleting}
              onClick={handleDelete}
              className="flex-1 border-2 border-danger bg-danger py-3 text-[15px] font-extrabold uppercase tracking-wide text-white disabled:opacity-50"
            >
              {deleting ? 'Deleting…' : 'Confirm delete'}
            </button>
            <button
              type="button"
              disabled={deleting}
              onClick={() => setConfirmingDelete(false)}
              className="flex-1 border-2 border-ink bg-paper py-3 text-[15px] font-extrabold uppercase tracking-wide text-ink disabled:opacity-50"
            >
              Cancel
            </button>
          </div>
        ) : (
          <button
            type="button"
            onClick={() => setConfirmingDelete(true)}
            className="border-2 border-danger bg-paper py-3 text-[15px] font-extrabold uppercase tracking-wide text-danger"
          >
            Delete task
          </button>
        )}
      </div>
    );
  }

  // Recurring tasks stay single-assignee (rotation advances one person at a
  // time server-side — see recurrence.pb.js), so editing one keeps the
  // plain dropdown instead of the multiselect tags.
  const isRecurring = !!task.recurrence;

  return (
    <form onSubmit={handleSubmit} className="flex flex-col gap-4 p-[18px]">
      {task.recurrence && (
        <p className="border-2 border-ink bg-paper px-3 py-2 text-[11px] font-extrabold uppercase tracking-wide text-ink/50">
          Part of a recurring series — this edits only this occurrence.
        </p>
      )}

      <label className="flex flex-col gap-1">
        <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">Title</span>
        <input
          autoFocus
          required
          value={title}
          onChange={(e) => setTitle(e.target.value)}
          className="border-2 border-ink bg-paper px-3 py-2 text-[15px] font-bold text-ink outline-none"
        />
      </label>

      <div className="flex gap-3">
        <label className="flex flex-1 flex-col gap-1">
          <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">Date</span>
          <input
            type="date"
            value={date}
            onChange={(e) => setDate(e.target.value)}
            className="border-2 border-ink bg-paper px-3 py-2 font-mono text-base text-ink outline-none"
          />
        </label>
        <label className="flex flex-1 flex-col gap-1">
          <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">
            Time (optional)
          </span>
          <input
            type="time"
            value={time}
            disabled={!date}
            onChange={(e) => setTime(e.target.value)}
            className="border-2 border-ink bg-paper px-3 py-2 font-mono text-base text-ink outline-none disabled:opacity-40"
          />
        </label>
      </div>

      {isRecurring ? (
        <label className="flex flex-col gap-1">
          <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">Assign to</span>
          <select
            value={assignee[0] ?? ''}
            onChange={(e) => setAssignee(e.target.value ? [e.target.value] : [])}
            className="border-2 border-ink bg-paper px-3 py-2 text-[15px] font-bold text-ink outline-none"
          >
            <option value="">Inbox (unassigned)</option>
            {members.map((m) => (
              <option key={m.id} value={m.id}>
                {m.name}
              </option>
            ))}
          </select>
        </label>
      ) : (
        <div className="flex flex-col gap-1">
          <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">
            Assign to (tap to toggle, none = inbox)
          </span>
          <div className="flex flex-wrap gap-1">
            {members.map((m) => {
              const selected = assignee.includes(m.id);
              return (
                <button
                  key={m.id}
                  type="button"
                  onClick={() => toggleAssignee(m.id)}
                  className={`border-2 border-ink px-2 py-1 text-[11px] font-extrabold uppercase ${
                    selected ? 'bg-ink text-white' : 'bg-paper text-ink'
                  }`}
                >
                  {m.name}
                </button>
              );
            })}
          </div>
        </div>
      )}

      <div className="flex flex-col gap-1">
        <div className="flex items-center justify-between">
          <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">
            Notes (optional, markdown)
          </span>
          <div className="flex gap-1">
            <button
              type="button"
              onClick={() => setNotesPreview(false)}
              className={`border-2 border-ink px-2 py-0.5 text-[11px] font-extrabold uppercase ${
                notesPreview ? 'bg-paper text-ink' : 'bg-ink text-white'
              }`}
            >
              Write
            </button>
            <button
              type="button"
              onClick={() => setNotesPreview(true)}
              className={`border-2 border-ink px-2 py-0.5 text-[11px] font-extrabold uppercase ${
                notesPreview ? 'bg-ink text-white' : 'bg-paper text-ink'
              }`}
            >
              Preview
            </button>
          </div>
        </div>
        {notesPreview ? (
          <div className="min-h-[72px] border-2 border-ink bg-paper px-3 py-2 text-[15px] text-ink">
            {notes.trim() ? (
              <Markdown options={MARKDOWN_OPTIONS}>{notes}</Markdown>
            ) : (
              <span className="text-ink/40">Nothing here yet.</span>
            )}
          </div>
        ) : (
          <textarea
            value={notes}
            onChange={(e) => setNotes(e.target.value)}
            rows={2}
            className="border-2 border-ink bg-paper px-3 py-2 text-[15px] font-bold text-ink outline-none"
          />
        )}
      </div>

      {error && <p className="text-[13px] font-bold text-danger">{error}</p>}

      <div className="flex gap-3">
        <button
          type="submit"
          disabled={submitting || !title.trim()}
          className="flex-1 border-2 border-ink bg-ink py-3 text-[15px] font-extrabold uppercase tracking-wide text-accent disabled:opacity-50"
        >
          {submitting ? 'Saving…' : 'Save changes'}
        </button>
        <button
          type="button"
          disabled={submitting}
          onClick={cancelEdit}
          className="flex-1 border-2 border-ink bg-paper py-3 text-[15px] font-extrabold uppercase tracking-wide text-ink disabled:opacity-50"
        >
          Cancel
        </button>
      </div>
    </form>
  );
}
