(async () => {
  const section = document.querySelector('#featured-prints');
  if (!section) return;
  const status = section.querySelector('#featured-status');

  const more = section.querySelector('#featured-more');
  const base = window.SOURCEBOUND_API || (location.protocol === 'file:' ? 'http://127.0.0.1:8098' : location.origin);
  try {
    const response = await fetch(base.replace(/\/$/, '') + '/v1/featured' + (more ? '' : '?covers=true'));
    if (!response.ok) throw new Error('Could not load featured books');
    const {prints} = await response.json();
    if (!prints.length) {
      status.textContent = 'No featured books are available right now.';
      return;
    }

    const list = section.querySelector('ul');
    const books = more ? prints.slice(0, 3) : prints;
    if (more) more.hidden = books.length === prints.length;
    for (const print of books) {
      const item = document.createElement('li');
      const snapshotLink = document.createElement('a');
      snapshotLink.href = 'snapshot.html?' + new URLSearchParams({id: print.id});
      const title = print.title || print.repository;
      snapshotLink.textContent = title;
      const heading = document.createElement(more ? 'h3' : 'h2');
      heading.append(snapshotLink);

      const printLink = document.createElement('a');
      printLink.href = snapshotLink.href;
      printLink.textContent = 'View or Print this book';
      printLink.setAttribute('aria-label', 'View or Print ' + title);
      const links = document.createElement('p');
      links.className = 'book-links';
      links.append(printLink);

      const details = document.createElement('p');
      details.textContent = `${print.edition} · ${print.volumes} ${print.volumes === 1 ? 'volume' : 'volumes'}`;
      item.append(heading);
      if (print.subtitle) {
        const subtitle = document.createElement('p');
        subtitle.className = 'muted';
        subtitle.textContent = print.subtitle;
        item.append(subtitle);
      }
      if (print.description) {
        const description = document.createElement('p');
        description.textContent = print.description;
        item.append(description);
      }
      item.append(details, links);
      if (!more) {
        showFrontCover(item, print.coverPreview, snapshotLink.href);
        for (const bookLink of item.querySelectorAll('a')) {
          bookLink.setAttribute('data-umami-event', 'Featured book click');
          bookLink.setAttribute('data-umami-event-title', title);
          bookLink.setAttribute('data-umami-event-snapshot', print.id);
        }
      }
      list.append(item);
    }
    status.textContent = '';
  } catch {
    status.textContent = 'Featured books are temporarily unavailable. Please try again later.';
  }
})();
