function appendAtomicView(container, row, openExistingActionForm, region = 'detail') {
  const template = document.getElementById(region === 'card' ? 'atomic-card' : 'atomic-view');
  if (!template || !row) return false;
  const fragment = template.content.cloneNode(true);
  const labels = JSON.parse(template.dataset.actions || '{}')[row.state];
  for (const element of fragment.querySelectorAll('[data-atom-field]')) {
    const key = element.dataset.atomField;
    const value = key.startsWith('fields.') ? row.fields?.[key.slice(7)] : row[key];
    element.textContent = value == null || value === '' ? '—' : String(value);
  }
  for (const button of fragment.querySelectorAll('[data-atom-action]')) {
    const action = button.dataset.atomAction;
    if (!Array.isArray(row.next_actions) || !row.next_actions.includes(action)) {
      button.remove();
      continue;
    }
    if (Array.isArray(labels)) {
      const step = labels.find(s => s.action === action &&
        Object.entries(s.when || {}).every(([key, value]) => row.fields?.[key] === value));
      if (step) button.textContent = step.label;
    }
    button.addEventListener('click', () => openExistingActionForm(row, action));
  }
  container.append(fragment);
  return true;
}
