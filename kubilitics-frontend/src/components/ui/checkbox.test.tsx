import { describe, it, expect } from 'vitest';
import { render, screen } from '@testing-library/react';
import { Checkbox } from './checkbox';

// Users read the old circular checkboxes as radio buttons ("can only select one
// namespace at a time"). The theme's --radius (1rem) turned `rounded-sm` into
// a 12px radius on a 16px box. A checkbox must stay a square.
describe('Checkbox', () => {
  it('is rectangular: fixed 4px radius, never a theme-radius class that can round to a circle', () => {
    render(<Checkbox aria-label="sel" />);
    const cls = screen.getByRole('checkbox').className;
    expect(cls).toContain('rounded-[4px]');
    expect(cls).not.toMatch(/rounded-(sm|md|lg|xl|2xl|3xl|full)\b/);
  });

  it('never uses `transition: all` (animates only the properties that change)', () => {
    render(<Checkbox aria-label="sel" />);
    const cls = screen.getByRole('checkbox').className;
    expect(cls).not.toMatch(/(^|\s)transition(-all)?(\s|$)/);
    expect(cls).toContain('transition-[background-color,border-color,transform]');
    expect(cls).toContain('motion-reduce:transition-none');
  });

  it('exposes checked, unchecked and indeterminate states to assistive tech', () => {
    const { rerender } = render(<Checkbox aria-label="sel" checked={false} />);
    expect(screen.getByRole('checkbox')).toHaveAttribute('aria-checked', 'false');
    rerender(<Checkbox aria-label="sel" checked />);
    expect(screen.getByRole('checkbox')).toHaveAttribute('aria-checked', 'true');
    rerender(<Checkbox aria-label="sel" checked="indeterminate" />);
    expect(screen.getByRole('checkbox')).toHaveAttribute('aria-checked', 'mixed');
  });
});
