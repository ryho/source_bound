(() => {
  const form = document.querySelector('#recover-form');
  if (!form) return;
  const input = form.elements.scans;
  const status = document.querySelector('#recover-status');
  const download = document.querySelector('#recover-download');
  let downloadURL;
  function clearDownload() {
    if (downloadURL) URL.revokeObjectURL(downloadURL);
    downloadURL = undefined;
    download.hidden = true;
    download.removeAttribute('href');
  }
  window.addEventListener('pagehide', clearDownload);
  form.addEventListener('input', () => { clearDownload(); status.textContent = ''; });
  form.addEventListener('submit', async event => {
    event.preventDefault();
    clearDownload();
    const scans = [...input.files].sort((a, b) => a.name.localeCompare(b.name, undefined, {numeric: true}));
    if (scans.length < 3 || scans.length > 10) {
      status.textContent = 'Choose between three and ten scans, starting with calibration and contents.';
      return;
    }
    const total = scans.reduce((sum, file) => sum + file.size, 0);
    if (total > 4 * 1024 * 1024) {
      status.textContent = 'The scans exceed 4 MiB total. Use the command-line instructions below.';
      return;
    }
    const body = new FormData();
    for (const scan of scans) body.append('scans', scan);
    const button = form.querySelector('button');
    button.disabled = true;
    status.textContent = 'Recovering file…';
    try {
      const api = (window.SOURCEBOUND_API || (location.protocol === 'file:' ? 'http://127.0.0.1:8098' : location.origin)).replace(/\/$/, '');
      const response = await fetch(api + '/v1/recover-book', { method: 'POST', body });
      if (!response.ok) {
        const error = await response.json().catch(() => null);
        throw new Error(error?.message || `Recovery failed (HTTP ${response.status}).`);
      }
      downloadURL = URL.createObjectURL(await response.blob());
      download.href = downloadURL;
      download.hidden = false;
      status.textContent = 'Files verified. Your ZIP is ready.';
    } catch (error) {
      status.textContent = error.message || 'Could not recover this scan. Try again.';
    } finally { button.disabled = false; }
  });
})();
