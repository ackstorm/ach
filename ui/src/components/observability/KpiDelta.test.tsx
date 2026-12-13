import { afterEach, describe, expect, it } from 'vitest';
import { cleanup, render } from '@testing-library/react';
import { Delta } from './KpiDelta';

afterEach(cleanup);

describe('Delta', () => {
  it('shows no arrow and no colour when nothing changed', () => {
    const { container } = render(<Delta pct={0} bad />);
    expect(container.textContent).toBe('0.0% vs previous period');
    expect(container.querySelector('.chg')).toBeNull();
  });

  it('keeps the arrow and colour for a real change', () => {
    const { container } = render(<Delta pct={-0.1} bad />);
    expect(container.textContent).toContain('▼');
    expect(container.querySelector('.chg.down')).not.toBeNull();
  });
});
