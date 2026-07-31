import { useState, type FormEvent } from 'react';
import { ClientResponseError } from 'pocketbase';
import { fromZonedTime } from 'date-fns-tz';
import { useAuth } from '../auth/AuthContext';
import { useMembers } from '../data/useMembers';
import { createTask } from '../data/mutations';

function describeError(err: ClientResponseError): string {
  const fieldErrors = Object.entries(err.response?.data ?? {}) as [string, { message?: string }][];
  if (fieldErrors.length > 0) {
    return fieldErrors.map(([field, e]) => `${field}: ${e.message ?? 'invalid'}`).join(', ');
  }
  return err.message || 'Could not add the task.';
}

interface QuickAddProps {
  onClose: () => void;
}

// Bottom-sheet add form: title, optional due/time, optional assignee, notes (§2.2).
export function QuickAdd({ onClose }: QuickAddProps) {
  const { householdTimezone } = useAuth();
  const { members } = useMembers();
  const [title, setTitle] = useState('');
  const [notes, setNotes] = useState('');
  const [assignee, setAssignee] = useState('');
  const [date, setDate] = useState('');
  const [time, setTime] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    if (!title.trim()) return;

    setSubmitting(true);
    setError(null);
    try {
      const hasTime = date && time;
      // The date/time picked are household-local wall-clock values (§6: day
      // bucketing runs in the household tz, not the device's), so anchor them
      // to the household tz rather than the browser's — otherwise a due date
      // can land on the wrong calendar day once dayBucketing reinterprets it.
      const due = date
        ? fromZonedTime(`${date}T${hasTime ? time : '00:00'}`, householdTimezone ?? 'UTC').toISOString()
        : null;
      await createTask({
        title: title.trim(),
        notes: notes.trim() || undefined,
        assignee: assignee || null,
        due,
        all_day: date ? !time : undefined,
        type: 'task',
        source: 'manual',
      });
      onClose();
    } catch (err) {
      setError(err instanceof ClientResponseError ? describeError(err) : 'Could not add the task.');
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <div className="fixed inset-0 z-50 flex items-end justify-center bg-ink/50 sm:items-center">
      <form
        onSubmit={handleSubmit}
        className="flex w-full max-w-md flex-col gap-4 border-t-[3px] border-ink bg-paper p-[18px] sm:border-[3px] sm:shadow-hard"
      >
        <div className="flex items-center justify-between">
          <h2 className="text-lg font-extrabold uppercase tracking-tight text-ink">Quick add</h2>
          <button
            type="button"
            onClick={onClose}
            aria-label="Close"
            className="text-lg font-extrabold text-ink/40"
          >
            &times;
          </button>
        </div>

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
          <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">
            Assign to
          </span>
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

        <label className="flex flex-col gap-1">
          <span className="text-[11px] font-extrabold uppercase tracking-wide text-ink/50">
            Notes (optional)
          </span>
          <textarea
            value={notes}
            onChange={(e) => setNotes(e.target.value)}
            rows={2}
            className="border-2 border-ink bg-paper px-3 py-2 text-[15px] font-bold text-ink outline-none"
          />
        </label>

        {error && <p className="text-[13px] font-bold text-danger">{error}</p>}

        <button
          type="submit"
          disabled={submitting || !title.trim()}
          className="border-2 border-ink bg-ink py-3 text-[15px] font-extrabold uppercase tracking-wide text-accent disabled:opacity-50"
        >
          {submitting ? 'Adding…' : 'Add task'}
        </button>
      </form>
    </div>
  );
}
