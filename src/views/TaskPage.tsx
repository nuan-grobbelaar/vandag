import { useMemo, useState, type FormEvent } from 'react';
import { useNavigate, useParams } from 'react-router-dom';
import { ClientResponseError } from 'pocketbase';
import { fromZonedTime, formatInTimeZone } from 'date-fns-tz';
import Markdown from 'markdown-to-jsx';
import { useAuth } from '../auth/AuthContext';
import { useMembers } from '../data/useMembers';
import { useTasks } from '../data/useTasks';
import { updateTask, deleteTask, toggleDone } from '../data/mutations';
import { useToast } from '../data/ToastContext';
import { formatTaskDueDateTime, daysOverdue } from '../data/dayBucketing';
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
  const { householdTimezone } = useAuth();
  const { members } = useMembers();
  const { tasks, loading } = useTasks();
  const { attempt, notify } = useToast();

  const task = tasks.find((t) => t.id === taskId);
  const tz = householdTimezone ?? 'UTC';

  const [mode, setMode] = useState<Mode>('view');
  const [title, setTitle] = useState('');
  const [notes, setNotes] = useState('');
  const [assignee, setAssignee] = useState('');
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
    setAssignee(task.assignee ?? '');
    setDate(task.due ? formatInTimeZone(new Date(task.due), tz, 'yyyy-MM-dd') : '');
    setTime(task.due && !task.all_day ? formatInTimeZone(new Date(task.due), tz, 'HH:mm') : '');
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

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    if (!title.trim() || !task) return;

    setSubmitting(true);
    setError(null);
    try {
      const result = await updateTask(task.id, {
        title: title.trim(),
        notes: notes.trim() || undefined,
        assignee: assignee || null,
        due: due ? due.toISOString() : null,
        all_day: date ? !time : undefined,
      });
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
      const deletedNow = await deleteTask(task.id);
      if (!deletedNow) notify('Will delete once back online');
      navigate(-1);
    } catch (err) {
      setError(err instanceof ClientResponseError ? describeError(err) : 'Could not delete the task.');
      setDeleting(false);
      setConfirmingDelete(false);
    }
  }

  if (mode === 'view') {
    const done = task.status === 'done';
    const assigneeName = members.find((m) => m.id === task.assignee)?.name ?? 'Inbox (unassigned)';
    const dueText = task.due ? formatTaskDueDateTime(task, tz) : 'No date';
    const lateDays = !done && task.due ? daysOverdue(task.due, tz) : 0;

    return (
      <div className="flex flex-col gap-4 p-[18px]">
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
            onClick={() => attempt(() => toggleDone(task.id, !done), 'Could not update task')}
            aria-label={done ? 'Mark not done' : 'Mark done'}
            className="flex h-7 w-7 shrink-0 items-center justify-center"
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
            <span>{assigneeName}</span>
          </div>
        </div>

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

      <label className="flex flex-col gap-1">
        <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">Assign to</span>
        <select
          value={assignee}
          onChange={(e) => setAssignee(e.target.value)}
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
