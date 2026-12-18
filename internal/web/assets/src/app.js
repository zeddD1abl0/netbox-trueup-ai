// The web UI's small JavaScript bundle: htmx plus the sidebar toggle.
//
// htmx is configured by the <meta name="htmx-config"> tag in the layout,
// which sets allowEval and allowScriptTags to false so that the strict
// Content Security Policy needs no unsafe-eval.
import htmx from 'htmx.org';

// htmx attaches itself to window; keep the reference explicit so bundlers
// don't drop the import.
window.htmx = htmx;

// Tell the CSS that JavaScript is running, so the narrow-screen sidebar
// becomes an off-canvas drawer instead of a static block.
document.documentElement.setAttribute('data-js', '');

// The sidebar is fixed on wide screens. On narrow screens it is an
// off-canvas drawer, opened by the menu button and closed by Escape, the
// backdrop or a navigation link. Without JavaScript the CSS shows the
// sidebar as a static block, so navigation still works.
(function () {
  const root = document.documentElement;
  const toggle = document.querySelector('[data-nav-toggle]');
  const sidebar = document.getElementById('sidebar');
  if (!toggle || !sidebar) {
    return;
  }

  function setOpen(open) {
    if (open) {
      root.setAttribute('data-nav-open', '');
    } else {
      root.removeAttribute('data-nav-open');
    }
    toggle.setAttribute('aria-expanded', open ? 'true' : 'false');
    if (open) {
      const first = sidebar.querySelector('a, button');
      if (first) {
        first.focus();
      }
    }
  }

  toggle.addEventListener('click', function () {
    setOpen(!root.hasAttribute('data-nav-open'));
  });

  document.addEventListener('keydown', function (event) {
    if (event.key === 'Escape' && root.hasAttribute('data-nav-open')) {
      setOpen(false);
      toggle.focus();
    }
  });

  document.querySelectorAll('[data-nav-close]').forEach(function (el) {
    el.addEventListener('click', function () {
      setOpen(false);
    });
  });

  sidebar.querySelectorAll('a').forEach(function (link) {
    link.addEventListener('click', function () {
      if (root.hasAttribute('data-nav-open')) {
        setOpen(false);
      }
    });
  });
})();
