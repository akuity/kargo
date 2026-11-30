import { renderToStaticMarkup } from 'react-dom/server';
import { MemoryRouter } from 'react-router-dom';
import { describe, expect, test } from 'vitest';

import { WizardBreadcrumb } from './wizard-breadcrumb';

// The crumbs' list items in order. Separators are list items of their own, so
// they are dropped.
const crumbs = (name: string) =>
  renderToStaticMarkup(
    <MemoryRouter>
      <WizardBreadcrumb name={name} />
    </MemoryRouter>
  )
    .split('<li')
    .slice(1)
    .filter((li) => !li.includes('ant-breadcrumb-separator'));

describe('WizardBreadcrumb', () => {
  test.for(['', 'demo'])('with name %j, links only the first crumb', (name) => {
    const [projects, ...rest] = crumbs(name);

    expect(projects).toContain('href="/"');
    expect(projects).toContain('Projects');
    expect(rest).toHaveLength(1);
    expect(rest[0]).not.toContain('<a');
  });

  test('stands in "New project" for the current page until it has a name', () => {
    expect(crumbs('').at(-1)).toContain('New project');
  });

  test('names the current page after the project', () => {
    expect(crumbs('demo').at(-1)).toContain('demo');
  });
});
