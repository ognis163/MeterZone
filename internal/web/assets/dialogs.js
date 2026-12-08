(() => {
  const dialog = document.querySelector('#notice-dialog');
  const title = dialog.querySelector('h2');
  const message = dialog.querySelector('p');
  const ok = dialog.querySelector('[value=ok]');
  const cancel = dialog.querySelector('[value=cancel]');
  let closed = Promise.resolve();

  function openNotice(text, confirm = false) {
    // Each pending action receives the answer to its own dialog.
    const result = closed.then(() => new Promise(resolve => {
      title.textContent = confirm ? 'Подтверждение' : 'Проверьте данные';
      message.textContent = text;
      cancel.hidden = !confirm;
      ok.textContent = confirm ? 'Подтвердить' : 'ОК';
      dialog.returnValue = '';
      dialog.addEventListener('close', () => resolve(dialog.returnValue === 'ok'), {once: true});
      dialog.showModal();
      (confirm ? cancel : ok).focus();
    }));
    closed = result;
    return result;
  }

  window.showFormNotice = text => openNotice(text);
  if (message.textContent.trim()) openNotice(message.textContent.trim());

  // A single failed submission may fire invalid for several fields.
  let invalidField;
  document.addEventListener('invalid', event => {
    const field = event.target;
    if (!field.form) return;
    event.preventDefault();
    if (invalidField) return;
    invalidField = field;
    const label = field.getAttribute('aria-label') ||
      field.labels?.[0]?.firstChild?.textContent.trim();
    const text = (label ? label + '. ' : '') + field.validationMessage;
    openNotice(text).then(() => {
      invalidField = null;
      field.focus();
    });
  }, true);

  const range = document.querySelector('.jt-range');
  range?.addEventListener('submit', event => {
    const months = range.elements.to.valueAsNumber - range.elements.from.valueAsNumber;
    if (Math.abs(months) > 120) {
      event.preventDefault();
      openNotice('Период больше 10 лет.');
    }
  });

  const pending = new WeakSet();
  document.addEventListener('submit', async event => {
    const form = event.target;
    if (event.defaultPrevented || form.method !== 'post') return;
    event.preventDefault();
    if (pending.has(form)) return;
    pending.add(form);
    const button = event.submitter;
    try {
      if (form.dataset.confirm && !await openNotice(form.dataset.confirm, true)) return;
      // A stale deletion review needs fresh counts and a new review token.
      if (form.elements.namedItem('impact') && form.elements.namedItem('confirmed')) {
        HTMLFormElement.prototype.submit.call(form);
        return;
      }
      const fields = new FormData(form, button || undefined);
      const body = form.enctype === 'multipart/form-data' ? fields : new URLSearchParams(fields);
      if (button) button.disabled = true;
      const response = await fetch(button?.getAttribute('formaction') || form.action, {
        method: 'POST', body, headers: {'X-MeterZone-Form': '1'}
      });
      const next = response.headers.get('Location');
      if (response.ok && next) {
        location.assign(next);
        return;
      }
      let text = await response.text();
      if (response.headers.get('Content-Type')?.includes('text/html')) {
        const page = new DOMParser().parseFromString(text, 'text/html');
        text = page.querySelector('#notice-message')?.textContent || '';
      }
      await openNotice(text.trim() || 'Не удалось выполнить действие.');
    } catch {
      await openNotice('Не удалось получить ответ сервера. Проверьте подключение.');
    } finally {
      if (button) button.disabled = false;
      pending.delete(form);
    }
  });
})();
