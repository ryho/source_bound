(() => {
  const form = document.querySelector('#recover-form');
  const demoButton = document.querySelector('#recover-sample');

  const base = window.SOURCEBOUND_API || (location.protocol === 'file:' ? 'http://127.0.0.1:8098' : location.origin);
  const endpoint = base.replace(/\/$/, '') + '/v1/recover-book';

  function recoveryControl(button, result) {
    const status = result.querySelector('[role=status]');
    const download = result.querySelector('a');
    let request;
    let downloadURL;

    function reset() {
      request?.abort();
      request = undefined;
      if (downloadURL) URL.revokeObjectURL(downloadURL);
      downloadURL = undefined;
      download.hidden = true;
      download.removeAttribute('href');
      status.textContent = '';
      button.disabled = false;
    }

    async function recover(getScans, pending, complete) {
      reset();
      const current = new AbortController();
      request = current;
      button.disabled = true;
      status.textContent = pending;

      try {
        const scans = await getScans(current.signal);
        const body = new FormData();
        for (const scan of scans) body.append('scans', scan);
        const response = await fetch(endpoint, { method: 'POST', body, signal: current.signal });
        if (!response.ok) {
          const error = await response.json().catch(() => null);
          throw new Error(error?.message || `Recovery failed (HTTP ${response.status}).`);
        }
        const archive = await response.blob();
        if (current.signal.aborted) return;
        downloadURL = URL.createObjectURL(archive);
        download.href = downloadURL;
        download.hidden = false;
        status.textContent = complete;
      } catch (error) {
        if (!current.signal.aborted) status.textContent = error.message || 'Could not recover the scans. Try again.';
      } finally {
        if (request === current) button.disabled = false;
      }
    }

    window.addEventListener('pagehide', reset);
    return { reset, recover };
  }

  if (form) {
    const input = form.elements.scans;
    const upload = recoveryControl(form.querySelector('button'), document.querySelector('#upload-result'));
    form.addEventListener('input', upload.reset);
    form.addEventListener('submit', event => {
      event.preventDefault();
      upload.recover(() => {
        const scans = [...input.files].sort((a, b) => a.name.localeCompare(b.name, undefined, {numeric: true}));
        if (scans.length < 3 || scans.length > 10) {
          throw new Error('Choose between three and ten scans, starting with calibration and contents.');
        }
        if (scans.reduce((total, scan) => total + scan.size, 0) > 4 * 1024 * 1024) {
          throw new Error('The scans exceed 4 MiB total. Use the command-line instructions below.');
        }
        return scans;
      }, 'Recovering files…', 'Files verified. Your ZIP is ready.');
    });

  }

  if (!demoButton) return;
  const sample = recoveryControl(demoButton, document.querySelector('#sample-result'));
  demoButton.addEventListener('click', () => {
    sample.recover(signal => Promise.all(['04-calibration.jpg', '05-contents.jpg', '06-source.jpg'].map(async name => {
      const response = await fetch('sample/' + name, { signal });
      if (!response.ok) throw new Error('Could not load the sample pages. Try again.');
      return new File([await response.blob()], name, { type: 'image/jpeg' });
    })), 'Reading the sample pages…', 'Recovered examples/greeting.go. Its checksum matches the one printed in the book.');
  });
})();
