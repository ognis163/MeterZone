(() => {
  const root = document.querySelector('[data-recognition-setup]');
  if (!root) return;
  const isNumber = text => /^\d+(?:[ \u00a0]\d{3})*(?:[.,]\d+)?$/.test(text.trim());

  for (const row of root.querySelectorAll('[data-rule]')) {
    const button = row.querySelector('[data-rule-test]');
    const status = row.querySelector('[data-rule-result]');
    const picker = row.querySelector('[data-rule-sample]');
    const loadStatus = row.querySelector('[data-rule-load]');
    const viewer = row.querySelector('[data-rule-text]');
    const useButtons = [...row.querySelectorAll('[data-rule-use]')];
    const field = name => row.querySelector('[name="rule_' + row.dataset.rule + '_' + name + '"]');
    let selected, lines = [], generation = 0, controller;

    function selectCell(cell, text = cell?.textContent) {
      selected = cell ? {cell, text: text.trim()} : null;
      viewer.querySelectorAll('.is-selected').forEach(el => el.classList.remove('is-selected'));
      if (cell) cell.classList.add('is-selected');
      row.querySelector('[data-rule-selection]').textContent = selected
        ? 'Выбрано — ' + selected.text : 'Значение не выбрано.';
      for (const control of useButtons) {
        control.disabled = !selected || (control.dataset.ruleUse !== 'match' && !isNumber(selected.text));
      }
    }

    function displayText(text) {
      viewer.replaceChildren();
      lines = text.split('\n').map(line => line.trim().split(/\s{2,}|\t/));
      lines.forEach((cells, lineIndex) => {
        const line = document.createElement('span');
        cells.forEach((text, column) => {
          const cell = document.createElement('span');
          cell.dataset.cell = column;
          cell.dataset.line = lineIndex;
          cell.textContent = text;
          if (isNumber(text)) {
            cell.tabIndex = 0;
            cell.setAttribute('role', 'button');
            cell.setAttribute('aria-label', 'Выбрать ' + text);
          }
          line.append(cell, document.createTextNode('    '));
        });
        viewer.append(line, document.createTextNode('\n'));
      });
      selectCell(null);
      row.querySelector('[data-rule-view]').hidden = false;
    }

    viewer.addEventListener('click', event => {
      const selection = window.getSelection();
      if (selection && !selection.isCollapsed) return;
      const cell = event.target.closest('[data-cell]');
      if (cell) selectCell(cell);
    });
    viewer.addEventListener('mouseup', () => {
      const selection = window.getSelection();
      if (!selection || selection.isCollapsed || !selection.rangeCount) return;
      const range = selection.getRangeAt(0);
      const start = range.startContainer.parentElement?.closest('[data-cell]');
      const end = range.endContainer.parentElement?.closest('[data-cell]');
      if (start && start === end && viewer.contains(start)) selectCell(start, selection.toString());
    });
    viewer.addEventListener('keydown', event => {
      if ((event.key === 'Enter' || event.key === ' ') && event.target.matches('[data-cell]')) {
        event.preventDefault();
        selectCell(event.target);
      }
    });

    for (const control of useButtons) {
      control.onclick = () => {
        if (!selected) return;
        const kind = control.dataset.ruleUse;
        const cells = lines[Number(selected.cell.dataset.line)];
        if (kind === 'match') {
          field('match').value = selected.text;
        } else {
          // A cell is the reusable source. A substring cannot define a column.
          if (!isNumber(selected.cell.textContent)) {
            showFormNotice('Выберите отдельное число в столбце. Для суммы внутри текста уточните правило поиска.');
            return;
          }
          field(kind).value = String(Number(selected.cell.dataset.cell) + 1);
          if (!field('match').value.trim()) {
            const description = cells.find(text => text.trim() && !isNumber(text));
            if (!description) {
              showFormNotice('Теперь выделите текст, по которому находить эту строку, и нажмите «Искать эту строку».');
            } else {
              field('match').value = description.slice(0, 300);
            }
          }
        }
        if (!field('name').value.trim()) field('name').value = picker.files[0].name.slice(0, 300);
        field('enabled').checked = true;
        const labels = [];
        if (field('amount').value) labels.push('Сумма — столбец ' + field('amount').value);
        if (field('quantity').value) labels.push('Количество — столбец ' + field('quantity').value);
        labels.push('Искать строку — ' + (field('match').value || 'выберите текст'));
        row.querySelector('[data-rule-mapping]').textContent = labels.join('\n');
        status.textContent = 'Нажмите «Проверить на образце», затем сохраните конструктор.';
      };
    }

    async function request(mode, signal) {
      const sample = picker.files[0];
      if (!sample || sample.size > 12 * 1024 ** 2) throw new Error('Выберите образец PDF до 12 МБ.');
      const body = new FormData();
      for (const input of row.querySelectorAll('[name]')) {
        if (input.type !== 'checkbox' || input.checked) body.append(input.name, input.value);
      }
      body.append('kind', row.dataset.rule);
      body.append('mode', mode);
      body.append('sample', sample);
      const response = await fetch(root.dataset.testUrl, {method: 'POST', body, signal});
      if (!response.ok) throw new Error(await response.text());
      return response.json();
    }

    picker.onchange = async () => {
      const version = ++generation;
      controller?.abort();
      controller = new AbortController();
      row.querySelector('[data-rule-view]').hidden = true;
      selectCell(null);
      status.textContent = '';
      if (!picker.files.length) { loadStatus.textContent = ''; return; }
      loadStatus.textContent = 'Чтение PDF…';
      button.disabled = true;
      try {
        const data = await request('text', controller.signal);
        if (version !== generation) return;
        displayText(data.Text);
        loadStatus.textContent = 'Текст готов. Выберите нужное число.';
      } catch (error) {
        if (version !== generation) return;
        loadStatus.textContent = error.message;
        showFormNotice(error.message);
      } finally {
        if (version === generation) button.disabled = false;
      }
    };

    button.onclick = async () => {
      const version = generation;
      button.disabled = true;
      status.textContent = 'Проверка…';
      try {
        const data = await request('test');
        if (version !== generation) return;
        const choices = data.Result.Candidates || [];
        status.textContent = choices.length
          ? choices.map(candidate => {
            return candidate.Row.trim() + ' → количество ' +
              (candidate.Quantity || '—') + ', сумма ' + candidate.Amount;
          }).join('\n')
          : 'Подходящие значения не найдены. Проверьте текст строки и столбцы.';
        if (choices.length > 1) status.textContent += ' Найдено несколько строк. При загрузке потребуется выбор.';
      } catch (error) {
        if (version !== generation) return;
        status.textContent = error.message;
        showFormNotice(error.message);
      } finally {
        if (version === generation) button.disabled = false;
      }
    };
  }
})();
