(() => {
  const form = document.querySelector('#recover-form');
  const input = document.querySelector('#scan-file');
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
  input.addEventListener('change', () => { clearDownload(); status.textContent = ''; });
  form.addEventListener('submit', async event => {
    event.preventDefault();
    clearDownload();
    const file = input.files[0];
    if (!file) { status.textContent = 'Choose a scan image first.'; return; }
    // Keep multipart data and its Lambda base64 envelope below the payload limit.
    if (file.size > 4 * 1024 * 1024) {
      status.textContent = 'This scan exceeds the website’s 4 MiB limit. Use a smaller image or recover it with the local command.';
      return;
    }
    const button = form.querySelector('button');
    button.disabled = true;
    status.textContent = 'Recovering file…';
    try {
      const api = (window.SOURCEBOUND_API || (location.protocol === 'file:' ? 'http://127.0.0.1:8098' : location.origin)).replace(/\/$/, '');
      const response = await fetch(api + '/v1/recover', { method: 'POST', body: new FormData(form) });
      if (!response.ok) {
        const error = await response.json().catch(() => null);
        throw new Error(error?.message || `Recovery failed (HTTP ${response.status}).`);
      }
      downloadURL = URL.createObjectURL(await response.blob());
      download.href = downloadURL;
      download.hidden = false;
      status.textContent = 'File recovered and checksum verified. Ready to download.';
    } catch (error) {
      status.textContent = error.message || 'Could not recover this scan. Try again.';
    } finally { button.disabled = false; }
  });
})();
