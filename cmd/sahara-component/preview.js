const byID = id => document.getElementById(id);
const path = [0];
function describe(command) {
  const params = Object.entries(command.fields || {}).map(([name, value]) => name + '=' + value);
  if (command.quantity) params.push('数量=' + command.quantity);
  return [command.action, ...params].join(' · ');
}
function paint() {
  const frame = steps[path.at(-1)];
  const previous = steps[path.at(-2) ?? 0];
  const choices = Object.keys(frame.next);
  const before = byID('before');
  const current = byID('current');
  const commands = byID('commands');
  before.replaceChildren();
  current.replaceChildren();
  commands.replaceChildren();
  appendAtomicView(before, previous.record, () => {}, 'card');
  appendAtomicView(before, previous.record, () => {});
  for (const button of before.querySelectorAll('button')) button.disabled = true;
  function advance(row, action) {
    if (row !== frame.record || !choices.includes(action)) return;
    path.push(frame.next[action]);
    paint();
  }
  appendAtomicView(current, frame.record, advance, 'card');
  appendAtomicView(current, frame.record, advance);
  for (const button of current.querySelectorAll('button')) {
    if (!choices.includes(button.dataset.atomAction)) button.disabled = true;
  }
  for (const action of choices) {
    const button = document.createElement('button');
    button.type = 'button';
    button.textContent = describe(steps[frame.next[action]].command);
    button.addEventListener('click', () => advance(frame.record, action));
    commands.append(button);
  }
  if (!choices.length) commands.textContent = '此演练分支已结束。';
  byID('status').textContent = frame.command.resource + '　/　版本 ' + frame.record.revision + '　/　已执行 ' + describe(frame.command);
  byID('back').disabled = path.length === 1;
}
byID('back').addEventListener('click', () => { if (path.length > 1) path.pop(); paint(); });
byID('reset').addEventListener('click', () => { path.length = 1; paint(); });
paint();
