import { Breadcrumb } from 'antd';
import { Link } from 'react-router-dom';

import { paths } from '@ui/config/paths';

// The last crumb is the current page, which the topbar sets apart from the
// links, so it is never the "Projects" link: "New project" stands in until the
// project has a name.
export const WizardBreadcrumb = ({ name }: { name: string }) => (
  <Breadcrumb
    items={[
      { title: <Link to={paths.projects}>Projects</Link> },
      { title: name ? <span className='font-mono'>{name}</span> : 'New project' }
    ]}
  />
);
