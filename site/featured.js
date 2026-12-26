(async () => {
  const section = document.querySelector('#featured-prints');
  if (!section) return;
  const status = section.querySelector('#featured-status');

  const base = window.SOURCEBOUND_API || (location.protocol === 'file:' ? 'http://127.0.0.1:8098' : location.origin);
  try {
    const response = await fetch(base.replace(/\/$/, '') + '/v1/featured');
    if (!response.ok) throw new Error('Could not load featured books');
    const prints = await response.json();
    if (!prints.length) {
      status.textContent = 'No featured books are available right now.';
      return;
    }

    const list = section.querySelector('ul');
    const more = section.querySelector('#featured-more');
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

      const repositoryLink = document.createElement('a');
      repositoryLink.href = 'repository.html?' + new URLSearchParams({url: print.repositoryUrl});
      repositoryLink.textContent = 'Repository and print history';
      repositoryLink.setAttribute('aria-label', 'Repository and print history for ' + title);
      const links = document.createElement('p');
      links.className = 'book-links';
      links.append(repositoryLink);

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
      list.append(item);
    }
    status.textContent = '';
  } catch {
    status.textContent = 'Featured books are temporarily unavailable. Please try again later.';
  }
})();
