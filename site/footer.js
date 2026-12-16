(() => {
  const footer = document.createElement('footer');
  footer.className = 'site-footer';

  const name = document.createElement('strong');
  name.textContent = 'Source Bound';
  const tagline = document.createElement('p');
  tagline.textContent = 'Print source code. Recover it from scans.';

  function link(text, href) {
    const anchor = document.createElement('a');
    anchor.textContent = text;
    anchor.href = href;
    return anchor;
  }

  const nav = document.createElement('nav');
  nav.setAttribute('aria-label', 'Footer');
  nav.append(
    link('About', 'index.html#why-print'),
    link('FAQ', 'faq.html'),
    link('Source code', 'https://github.com/ryho/source_bound'),
  );
  const order = document.body.dataset.page === 'order' && new URLSearchParams(location.search).get('id');
  const contactURL = order ? 'contact.html?' + new URLSearchParams({order}) : 'contact.html';
  nav.append(link('Contact', contactURL));

  const credit = document.createElement('p');
  credit.append('Created by ', link('Ryan Hollis', 'https://ryho.io'));
  footer.append(name, tagline, nav, credit);
  document.body.append(footer);
})();
