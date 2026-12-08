(() => {
  const root = document.querySelector('[data-recognition-setup]');
  if (!root) return;

  for (const row of root.querySelectorAll('[data-rule]')) {
    const button = row.querySelector('[data-rule-test]');
    const status = row.querySelector('[data-rule-result]');
    button.onclick = async () => {
      const sample = row.querySelector('[data-rule-sample]').files[0];
      if (!sample || sample.size > 12 * 1024 ** 2) {
        showFormNotice('Выберите образец PDF до 12 МБ.');
        return;
      }
      button.disabled = true;
      status.textContent = 'Проверка…';
      try {
        const body = new FormData();
        for (const input of row.querySelectorAll('[name]')) {
          if (input.type !== 'checkbox' || input.checked) {
            body.append(input.name, input.value);
          }
        }
        body.append('kind', row.dataset.rule);
        body.append('sample', sample);
        const response = await fetch(root.dataset.testUrl, {method: 'POST', body});
        if (!response.ok) throw new Error(await response.text());
        const data = await response.json();
        const lines = data.Text.split('\n').map(line => {
          return line.trim().split(/\s{2,}|\t/).map((cell, index) => {
            return (index + 1) + ') ' + cell;
          }).join(' | ');
        });
        row.querySelector('[data-rule-text]').textContent = lines.join('\n');
        const choices = data.Result.Candidates || [];
        status.textContent = choices.length
          ? choices.map(candidate => {
            return candidate.Row.trim() + ' → количество ' +
              (candidate.Quantity || '—') + ', сумма ' + candidate.Amount;
          }).join('\n')
          : 'Подходящие значения не найдены. Проверьте текст строки и столбцы.';
        if (choices.length > 1) {
          status.textContent += ' Найдено несколько строк. При загрузке потребуется выбор.';
        }
      } catch (error) {
        status.textContent = error.message;
        showFormNotice(error.message);
      } finally {
        button.disabled = false;
      }
    };
  }
})();
