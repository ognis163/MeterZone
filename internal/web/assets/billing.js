(() => {
  const root = document.querySelector('.billing');
  const path = root.dataset.path;
  const month = document.querySelector('#bill-month');
  month.addEventListener('change', () => {
    if (month.value && month.validity.valid) location.assign(path.slice(0, path.lastIndexOf('/') + 1) + month.value);
  });
  async function chooseRecognition(value) {
    const choices = value.Candidates || [];
    if (choices.length <= 1) return value;
    const dialog = document.createElement('dialog');
    dialog.className = 'app-dialog';
    const title = document.createElement('h2');
    title.textContent = 'Выберите строку квитанции';
    const list = document.createElement('div');
    list.className = 'bill-stack';
    dialog.append(title, list);
    document.body.append(dialog);
    return new Promise(resolve => {
      let selected = null;
      for (const candidate of choices) {
        const button = document.createElement('button');
        button.type = 'button';
        button.className = 'btn btn-ghost';
        button.textContent = candidate.Row.trim() + ' · Количество ' +
          (candidate.Quantity || '—') + ' · Сумма ' + candidate.Amount;
        button.onclick = () => { selected = candidate; dialog.close(); };
        list.append(button);
      }
      const cancel = document.createElement('button');
      cancel.type = 'button';
      cancel.className = 'btn';
      cancel.textContent = 'Заполнить вручную';
      cancel.onclick = () => dialog.close();
      list.append(cancel);
      dialog.addEventListener('close', () => {
        dialog.remove();
        resolve(selected ? {...value, ...selected, Candidates: []} : {Quantity:'', Amount:''});
      }, {once:true});
      dialog.showModal();
    });
  }
  async function post(url, body, options = {}) {
    const response = await fetch(path + url, {method: 'POST', body, ...options});
    if (!response.ok) throw new Error((await response.text()).trim() || 'Ошибка запроса');
    return response;
  }
  const mail = document.querySelector('#bill-mail');
  if (mail) {
    const compose = document.querySelector('#compose');
    compose.onclick = () => {
      mail.hidden = !mail.hidden;
      compose.setAttribute('aria-expanded', String(!mail.hidden));
      if (!mail.hidden) mail.elements.to.focus();
    };
    mail.onsubmit = async event => {
      event.preventDefault();
      const button = mail.querySelector('button');
      const status = document.querySelector('#mail-status');
      button.disabled = true;
      try {
        status.textContent = 'Отправка…';
        await post('/mail', new URLSearchParams(new FormData(mail)));
        status.textContent = 'Письмо отправлено.';
      } catch (err) { status.textContent = err.message; showFormNotice(err.message); }
      finally { button.disabled = false; }
    };
    return;
  }
  const form = document.querySelector('#bill-draft');
  const issue = document.querySelector('#issue');
  const status = document.querySelector('#bill-status');
  const files = new Map();
  const waterSources = new Map(); // Automatically filled service -> upload row.
  const advanceAmounts = new WeakMap();
  const fileContents = new WeakMap();
  const pending = new Map();
  const download = document.querySelector('#bill-download');
  const archiveStatus = document.querySelector('#archive-status');
  let previewTimer, previewController, revision = 0, issuing = false, downloading = false, preparingAdvance = false;
  let draftDB;
  let filesRevision = 0, savingFiles = false;
  let restoring = true;
  const draftState = document.querySelector('#draft-state');
  const missingButton = document.querySelector('#bill-missing');
  const draftFields = () => [...form.querySelectorAll('input[name]:not([type=hidden])')];
  const serviceFields = [...form.querySelectorAll('.bill-fields')].map(row => [...row.querySelectorAll('input')]);
  function missingFields() {
    let started = false;
    for (const fields of serviceFields) {
      const active = fields.some(el => el.value !== '' || el.validity.badInput);
      for (const el of fields) el.required = active;
      started ||= active;
      if (fields.length === 2) {
        const [qty, amount] = fields;
        qty.setCustomValidity(qty.valueAsNumber === 0 && amount.valueAsNumber > 0
          ? 'Укажите количество для положительного начисления.' : '');
      }
    }
    return {started, invalid: draftFields().filter(el => !el.validity.valid)};
  }
  missingButton.onclick = () => (missingFields().invalid[0] || serviceFields[0]?.[0])?.focus();
  function summarize() {
    const {started, invalid} = missingFields();
    const count = [...files.values()].reduce((n,group) => n + group.length, 0);
    missingButton.hidden = started && !invalid.length;
    const total = document.querySelector('#bill-total').textContent;
    document.querySelector('#issue-summary').textContent =
      (!started ? 'Заполните хотя бы одну услугу' : invalid.length ? 'Проверьте поля: ' + invalid.length : 'Готово к выпуску') +
      ' · К оплате: ' + total + ' · Счёт и акт · Вложений: ' + count;
  }
  async function persistDraft(withFiles = false) {
    summarize();
    if (restoring || !draftDB || issuing) return;
    const revision = withFiles ? ++filesRevision : filesRevision;
    try {
      let groups;
      if (withFiles) {
        savingFiles = true;
        draftState.textContent = 'Сохранение черновика…';
        groups = await Promise.all([...files].map(async ([kind, group]) => {
          const entries = await Promise.all(group.map(async file => ({
            name:file.name, type:file.type, lastModified:file.lastModified,
            bytes:(await bytesOf(file)).buffer, amount:advanceAmounts.get(file)
          })));
          return [kind, entries, [...waterSources].filter(([,source]) => source === kind).map(([row]) => row)];
        }));
        if (revision !== filesRevision || issuing) return;
      }
      const tx = draftDB.transaction(withFiles ? ['fields','files'] : ['fields'], 'readwrite');
      const values = draftFields().filter(el => el.name !== 'number' || el.value !== el.defaultValue);
      tx.objectStore('fields').put(Object.fromEntries(values.map(el => [el.name,el.value])),path);
      if (withFiles) tx.objectStore('files').put(groups,path);
      await new Promise((resolve,reject) => { tx.oncomplete=resolve; tx.onabort=reject; });
      if (revision !== filesRevision) return;
      if (withFiles) savingFiles = false;
      if (!savingFiles) draftState.textContent = 'Черновик сохранён в этом браузере.';
    } catch (_) {
      if (revision !== filesRevision) return;
      if (withFiles) savingFiles = false;
      draftState.textContent = 'Черновик не сохранён. Проверьте свободное место в браузере.';
    }
  }
  async function openDraft() {
    form.inert = true;
    try {
      draftDB = await new Promise((resolve,reject) => {
        const request = indexedDB.open('meterzone-billing-drafts',1);
        request.onupgradeneeded = () => { request.result.createObjectStore('fields'); request.result.createObjectStore('files'); };
        request.onsuccess = () => resolve(request.result);
        request.onerror = () => reject(request.error);
      });
      const tx = draftDB.transaction(['fields','files']);
      const load = store => new Promise((resolve,reject) => {
        const req=tx.objectStore(store).get(path);
        req.onsuccess=()=>resolve(req.result); req.onerror=()=>reject(req.error);
      });
      const [values,groups]=await Promise.all([load('fields'),load('files')]);
      if (values) {
        for (const el of draftFields()) if (Object.hasOwn(values,el.name)) el.value=values[el.name];
        date.dispatchEvent(new Event('input'));
        draftState.textContent='Черновик восстановлен.';
      }
      for (const [kind,group,linkedRows = []] of groups || []) {
        files.set(kind,group.map(entry => {
          const file = entry.file || new File([entry.bytes],entry.name,{type:entry.type,lastModified:entry.lastModified});
          if (entry.bytes) fileContents.set(file,Promise.resolve(new Uint8Array(entry.bytes)));
          if (entry.amount !== undefined) advanceAmounts.set(file,entry.amount);
          return file;
        }));
        for (const row of linkedRows) if (service(row)) waterSources.set(row, kind);
      }
      listFiles(); if (values) preview();
    } catch (_) { draftState.textContent='Браузер не может сохранить черновик. Оставьте вкладку открытой до выпуска.'; }
    finally { restoring=false; form.inert=false; summarize(); }
  }
  const field = name => form.elements.namedItem(name);
  const date = field('date');
  const pickerDate = document.querySelector('#bill-date-picker');
  date.addEventListener('input', () => {
    const parts = date.value.split('.');
    pickerDate.value = parts.length === 3 ? parts.reverse().join('-') : '';
    date.setCustomValidity(pickerDate.value ? '' : 'Введите дату в формате ДД.ММ.ГГГГ');
  });
  pickerDate.addEventListener('change', () => {
    if (pickerDate.value) {
      date.value = pickerDate.value.split('-').reverse().join('.');
      date.dispatchEvent(new Event('input', {bubbles:true}));
    }
  });
  function preview() {
    const version = ++revision;
    clearTimeout(previewTimer);
    previewController?.abort();
    persistDraft();
    previewTimer = setTimeout(async () => {
      previewController = new AbortController();
      try {
        const res = await post('/preview', new URLSearchParams(new FormData(form)), {signal:previewController.signal});
        const data = await res.json();
        if (version !== revision) return;
        document.querySelector('#bill-total').textContent = data.Total;
        summarize();
        data.Pages.forEach((pages, i) => {
          const parent = root.querySelector('[data-preview="' + i + '"]');
          parent.innerHTML = pages.join('');
        });
        if (!issuing) status.textContent = '';
      } catch (err) { if (version === revision && !issuing) status.textContent = err.message; }
    }, 140);
  }
  function service(kind) { return root.querySelector('[data-service="' + kind + '"]'); }
  function clearService(kind) {
    pending.get(kind)?.abort();
    pending.delete(kind);
    waterSources.delete(kind);
    for (const [row, source] of waterSources) {
      if (source !== kind) continue;
      waterSources.delete(row);
      resetFields(row);
      service(row).querySelector('[data-source]').textContent = '';
    }
    resetFields(kind);
    issue.disabled = issuing || pending.size > 0 || preparingAdvance;
    preview();
  }
  function resetFields(kind) {
    for (const input of service(kind).querySelectorAll('.bill-fields input')) {
      input.readOnly = false;
      input.value = input.defaultValue;
    }
  }
  function listFiles() {
    const list = document.querySelector('#bill-files');
    list.replaceChildren();
    for (const [kind, group] of files) {
      group.forEach((file, index) => {
        const li = document.createElement('li');
        const remove = document.createElement('button');
        remove.type = 'button'; remove.className = 'bill-remove'; remove.textContent = 'Убрать';
        remove.disabled = preparingAdvance;
        remove.setAttribute('aria-label', 'Убрать ' + file.name);
        remove.onclick = () => {
          group.splice(index, 1);
          if (kind !== 'receipt') {
            clearService(kind);
            if (kind === 'power_advance') updateAdvance(group);
            service(kind).querySelector('[data-source]').textContent = 'Введите значения или загрузите счёт.';
          }
          listFiles();
        };
        li.append(file.name + ' ', remove); list.append(li);
      });
    }
    document.querySelector('#bill-count').textContent = list.children.length;
    download.disabled = downloading || !list.children.length;
    archiveStatus.textContent = '';
    persistDraft(true);
  }
  function appendFiles(body) {
    for (const [kind, group] of files) for (const file of group) body.append(kind, file);
  }
  function updateAdvance(group) {
    const complete = group.length && group.every(file => advanceAmounts.has(file));
    field('amt_power_advance').value = complete
      ? (group.reduce((sum, file) => sum + advanceAmounts.get(file), 0) / 100).toFixed(2) : '';
  }
  function bytesOf(file) {
    if (!fileContents.has(file)) {
      fileContents.set(file, file.arrayBuffer().then(buffer => new Uint8Array(buffer)));
    }
    return fileContents.get(file);
  }
  async function sameFile(left, right) {
    if (left.size !== right.size) return false;
    const [a, b] = await Promise.all([bytesOf(left), bytesOf(right)]);
    return a.every((byte, index) => byte === b[index]);
  }
  download.onclick = async () => {
    downloading = download.disabled = true;
    archiveStatus.textContent = 'Подготовка архива…';
    try {
      const body = new FormData();
      body.append('token', field('token').value);
      appendFiles(body);
      const response = await post('/files', body);
      const url = URL.createObjectURL(await response.blob());
      const link = document.createElement('a');
      link.href = url;
      link.download = 'Файлы — ' + month.value + '.zip';
      document.body.append(link);
      link.click();
      link.remove();
      setTimeout(() => URL.revokeObjectURL(url), 30000);
      archiveStatus.textContent = '';
    } catch (err) { archiveStatus.textContent = err.message; showFormNotice(err.message); }
    finally {
      downloading = false;
      download.disabled = ![...files.values()].some(group => group.length);
    }
  };
  for (const picker of root.querySelectorAll('[data-pick]')) {
    const kind = picker.dataset.pick;
    const input = root.querySelector('[data-upload="' + kind + '"]');
    picker.onclick = () => input.click();
    input.onchange = async () => {
      let selected = [...input.files]; input.value = '';
      if (!selected.length || issuing) return;
      let skipped = 0;
      if (kind === 'power_advance') {
        if (preparingAdvance) return;
        const note = service(kind).querySelector('[data-source]');
        if (selected.some(file => file.size > 12 * 1024 ** 2)) {
          note.textContent = 'Выберите файлы до 12 МБ каждый.';
          showFormNotice(note.textContent);
          return;
        }
        preparingAdvance = picker.disabled = issue.disabled = true;
        listFiles();
        try {
          const group = files.get(kind) || [];
          const unique = [...group];
          let totalBytes = [...files.values()].flat().reduce((sum, file) => sum + file.size, 0);
          for (const file of selected) {
            let duplicate = false;
            for (const existing of unique) {
              if (await sameFile(existing, file)) { duplicate = true; break; }
            }
            if (duplicate) skipped++;
            else {
              totalBytes += file.size;
              if (totalBytes > 30 * 1024 ** 2) {
                note.textContent = 'Выберите файлы до 12 МБ каждый, суммарно до 30 МБ.';
                showFormNotice(note.textContent);
                return;
              }
              unique.push(file);
            }
          }
          if (unique.length === group.length) {
            note.textContent = 'Этот файл уже добавлен. Повтор пропущен, сумма сохранена.';
            return;
          }
          selected = unique;
        } catch (err) {
          note.textContent = 'Не удалось прочитать файл. Выберите PDF ещё раз.';
          showFormNotice(note.textContent);
          return;
        } finally {
          preparingAdvance = picker.disabled = false;
          listFiles();
          issue.disabled = issuing || pending.size > 0;
        }
      }
      const kept = [...files].filter(([key]) => kind === 'receipt' || key !== kind).flatMap(([,group]) => group);
      const totalBytes = kept.concat(selected).reduce((sum, f) => sum + f.size, 0);
      if (selected.some(f => f.size > 12 * 1024 ** 2) || totalBytes > 30 * 1024 ** 2) {
        listFiles();
        const target = kind === 'receipt' ? status : service(kind).querySelector('[data-source]');
        target.textContent = 'Выберите файлы до 12 МБ каждый, суммарно до 30 МБ.';
        showFormNotice(target.textContent);
        return;
      }
      if (kind === 'receipt') {
        files.set(kind, [...(files.get(kind) || []), ...selected]); listFiles(); return;
      }
      clearService(kind);
      files.set(kind, selected); listFiles();
      const controller = new AbortController();
      pending.set(kind, controller);
      const note = service(kind).querySelector('[data-source]');
      const qty = field('qty_' + kind), amt = field('amt_' + kind);
      if (qty) qty.readOnly = true;
      amt.readOnly = issue.disabled = true;
      note.textContent = 'Извлечение данных из PDF…';
      try {
        const values = await Promise.all(selected.map(async file => {
          const res = await post('/recognize/' + kind, file, {signal:controller.signal});
          const value = await chooseRecognition(await res.json());
          if (kind === 'power_advance' && value.Amount) {
            advanceAmounts.set(file, Math.round(Number(value.Amount) * 100));
          }
          return value;
        }));
        if (pending.get(kind) !== controller) return;
        const v = values[0];
        if (kind === 'power_advance') updateAdvance(selected);
        else {
          if (qty) qty.value = v.Quantity;
          if (v.Amount) amt.value = v.Amount;
          for (const [row, value] of Object.entries(v.Water || {})) {
            if (row === kind || !service(row) || pending.has(row) || files.get(row)?.length) continue;
            const quantity = field('qty_' + row), amount = field('amt_' + row);
            if (quantity.value || amount.value) continue;
            quantity.value = value.Quantity;
            amount.value = value.Amount;
            waterSources.set(row, kind);
            service(row).querySelector('[data-source]').textContent = 'Из PDF по адресу объекта · ' + selected[0].name;
          }
        }
        const complete = values.every(value => value.Amount) && (!qty || qty.value);
        note.textContent = complete
          ? (kind === 'power_advance' ? 'Из PDF · сумма авансов с НДС · файлов ' + selected.length : 'Из PDF · проверьте значения')
          : 'Проверьте и заполните нераспознанные поля.';
        if (v.AddressTable) note.textContent = complete ? 'Из PDF по адресу объекта · проверьте значения'
          : 'Проверьте адрес в карточке объекта. Однозначная строка с объёмом и суммой не найдена.';
        if (!complete) showFormNotice(note.textContent);
        if (skipped) note.textContent += ' Повторные файлы пропущены: ' + skipped + '.';
      } catch (err) {
        if (pending.get(kind) === controller) {
          note.textContent = 'Не удалось извлечь значения. Заполните поля вручную.';
          showFormNotice(note.textContent);
        }
      } finally {
        if (pending.get(kind) === controller) {
          pending.delete(kind);
          if (qty) qty.readOnly = false;
          amt.readOnly = false; issue.disabled = pending.size > 0 || issuing || preparingAdvance;
          preview(); persistDraft(true);
        }
      }
    };
  }
  form.addEventListener('input', e => {
    if (!e.target.matches('[name]') || issuing) return;
    const row = e.target.closest('[data-service]');
    if (row && waterSources.delete(row.dataset.service)) {
      row.querySelector('[data-source]').textContent = 'Изменено вручную.';
      persistDraft(true);
    }
    preview();
  });
  openDraft();
  form.onsubmit = async event => {
    event.preventDefault(); if (pending.size || issuing || preparingAdvance) return;
    if (!missingFields().started) {
      showFormNotice('Заполните хотя бы одну услугу за выбранный месяц.').then(() => serviceFields[0]?.[0].focus());
      return;
    }
    if (!form.reportValidity()) return;
    issuing = true; issue.disabled = true; status.textContent = 'Сохранение комплекта на сервере…';
    clearTimeout(previewTimer);
    previewController?.abort();
    revision++;
    const controls = [...form.querySelectorAll('input, button')].map(control => [control, control.disabled]);
    try {
      const body = new FormData(form);
      appendFiles(body);
      for (const [control] of controls) control.disabled = true;
      await post('/issue', body);
      if (draftDB) {
        const tx=draftDB.transaction(['fields','files'],'readwrite');
        tx.objectStore('fields').delete(path);tx.objectStore('files').delete(path);
        await new Promise(resolve => {tx.oncomplete=resolve;tx.onabort=resolve;});
      }
      location.replace(path);
    } catch (err) {
      for (const [control, disabled] of controls) control.disabled = disabled;
      status.textContent = err.message;
      showFormNotice(err.message);
      issuing = false; issue.disabled = false;
    }
  };
})();
