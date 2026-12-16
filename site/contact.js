(() => {
  const form = document.querySelector('#contact-form');
  const status = document.querySelector('#contact-status');
  const button = form.querySelector('button');
  const api = (window.SOURCEBOUND_API || location.origin).replace(/\/$/, '');
  if (location.protocol === 'file:' && !window.SOURCEBOUND_API) {
    status.textContent = 'Open the contact page through the site to send a message.';
    button.disabled = true;
    return;
  }
  const order = new URLSearchParams(location.search).get('order');
  if (order && /^[A-Z2-7]{26}$/.test(order)) form.elements.order.value = order;

  form.addEventListener('submit', async event => {
    event.preventDefault();
    button.disabled = true;
    status.textContent = 'Sending…';
    try {
      const response = await fetch(api + '/v1/contact', {
        method: 'POST',
        headers: {'Content-Type': 'application/json'},
        body: JSON.stringify(Object.fromEntries(new FormData(form))),
      });
      if (!response.ok) {
        const data = await response.json().catch(() => null);
        throw new Error(data?.message || 'Your message could not be sent.');
      }
      form.reset();
      status.textContent = 'Message sent.';
    } catch (error) {
      status.textContent = error.message;
    } finally {
      button.disabled = false;
    }
  });
})();
