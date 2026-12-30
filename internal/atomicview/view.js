function appendAtomicView(container, row, openExistingActionForm) {
  const template = document.getElementById('atomic-view');
  if (!template || !row) return false;
  const fragment = template.content.cloneNode(true);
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
    button.addEventListener('click', () => openExistingActionForm(row, action));
  }
  container.append(fragment);
  return true;
}
