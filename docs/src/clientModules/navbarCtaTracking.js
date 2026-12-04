import ExecutionEnvironment from '@docusaurus/ExecutionEnvironment';

// Sends a Google Analytics event when a navbar call-to-action button (Sign Up,
// Request a Demo) is clicked. The buttons are the navbar items that set
// `data-cta` in docusaurus.config.js.
//
// `window.gtag` only exists in production builds, and the gtag plugin turns it
// into a no-op until the visitor accepts the cookie banner.
function trackCtaClick(event) {
  const link = event.target.closest?.('a[data-cta]');
  if (!link || typeof window.gtag !== 'function') {
    return;
  }
  try {
    window.gtag('event', 'cta_click', {
      cta_name: link.dataset.cta,
      cta_location: link.closest('.navbar-sidebar') ? 'mobile_menu' : 'navbar',
      link_url: link.href,
    });
  } catch {
    // gtag() can throw when the Google Analytics script is blocked. Tracking
    // must never get in the way of the click.
  }
}

if (ExecutionEnvironment.canUseDOM) {
  document.addEventListener('click', trackCtaClick);
  // A middle-click opens the link in a new tab and fires `auxclick`, not
  // `click`.
  document.addEventListener('auxclick', (event) => {
    if (event.button === 1) {
      trackCtaClick(event);
    }
  });
}
