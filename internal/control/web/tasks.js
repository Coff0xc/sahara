"use strict";

// Only user-initiated work owns the loading indicators. Background refreshes
// share data functions with these handlers and should never flash the toolbar.
const pendingTasks = new WeakMap();
async function trackTask(button, task) {
  const indicators = [$("task-line")];
  if (button) indicators.push(button);
  for (const target of indicators) {
    pendingTasks.set(target, (pendingTasks.get(target) || 0) + 1);
    target.setAttribute("aria-busy", "true");
  }
  try {
    return await task();
  } finally {
    for (const target of indicators) {
      const count = pendingTasks.get(target) - 1;
      pendingTasks.set(target, count);
      if (!count) target.removeAttribute("aria-busy");
    }
  }
}
function onTask(target, type, handler) {
  target.addEventListener(type, event => {
    const button = type === "submit" ? event.submitter : target;
    return trackTask(button, () => handler(event));
  });
}
