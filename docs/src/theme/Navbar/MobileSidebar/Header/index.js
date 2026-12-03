import React from 'react';
import Link from '@docusaurus/Link';
import useDocusaurusContext from '@docusaurus/useDocusaurusContext';
import Header from '@theme-original/Navbar/MobileSidebar/Header';

// Adds the Sign Up / Request a Demo buttons under the mobile menu header, so
// they stay visible on both the main menu and the docs sidebar panel. The
// buttons are the navbar items marked with the `navbar-cta` class in
// docusaurus.config.js.
export default function NavbarMobileSidebarHeader(props) {
  const {siteConfig} = useDocusaurusContext();
  const ctaItems = siteConfig.themeConfig.navbar.items.filter((item) =>
    item.className?.split(' ').includes('navbar-cta'),
  );

  return (
    <>
      <Header {...props} />
      {ctaItems.length > 0 && (
        <div className="navbar-sidebar__cta">
          {ctaItems.map((item) => (
            <Link
              key={item.href}
              className={item.className}
              href={item.href}
              data-cta={item['data-cta']}>
              {item.label}
            </Link>
          ))}
        </div>
      )}
    </>
  );
}
