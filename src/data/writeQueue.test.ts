import { describe, expect, it } from 'vitest';
import { nextQueuedAt } from './writeQueue';

describe('queuedAt ordering', () => {
  it('is strictly increasing even within one millisecond or if the clock steps back', () => {
    const a = nextQueuedAt(1_000_000);
    const b = nextQueuedAt(1_000_000);
    const c = nextQueuedAt(999_000);
    expect(b).toBeGreaterThan(a);
    expect(c).toBeGreaterThan(b);
  });
});
