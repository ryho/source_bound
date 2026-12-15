(async () => {
  const section = document.querySelector('#featured-prints');
  if (!section) return;

  const base = window.SOURCEBOUND_API || (location.protocol === 'file:' ? 'http://127.0.0.1:8098' : location.origin);
  try {
    const response = await fetch(base.replace(/\/$/, '') + '/v1/featured');
    if (!response.ok) return;
    const prints = await response.json();
    if (!prints.length) return;

    const list = section.querySelector('ul');
    for (const print of prints) {
      const item = document.createElement('li');
      const snapshotLink = document.createElement('a');
      snapshotLink.href = 'snapshot.html?' + new URLSearchParams({id: print.id});
      snapshotLink.textContent = print.title || print.repository;

      const repositoryLink = document.createElement('a');
      repositoryLink.href = 'repository.html?' + new URLSearchParams({url: print.repositoryUrl});
      repositoryLink.textContent = 'Repository and print history';

      const details = document.createElement('p');
      details.textContent = `${print.edition} · ${print.volumes} ${print.volumes === 1 ? 'volume' : 'volumes'}`;
      item.append(snapshotLink);
      if (print.subtitle) {
        const subtitle = document.createElement('p');
        subtitle.textContent = print.subtitle;
        item.append(subtitle);
      }
      if (print.description) {
        const description = document.createElement('p');
        description.textContent = print.description;
        item.append(description);
      }
      item.append(details, repositoryLink);
      list.append(item);
    }
    section.hidden = false;
  } catch {
    // The repository and recovery forms remain usable if featured prints are unavailable.
  }
})();
