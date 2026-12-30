// This optional check is isolated from the board and never initiates I/O.
const environmentChoice = (() => {
  const host = document.getElementById("environment");
  if (!host) return () => null;

  function compareLanguage() {
    try {
      const primary = tag => new Intl.Locale(tag).language;
      const ui = primary(navigator.language);
      const dates = primary(new Intl.DateTimeFormat().resolvedOptions().locale);
      if (!ui || !dates || ui === "und" || dates === "und") return "unknown";
      return ui === dates ? "match" : "mismatch";
    } catch {
      return "unknown";
    }
  }

  function compareOffset() {
    try {
      // Both APIs must sample the same instant, including at DST boundaries.
      const now = new Date();
      const actual = -now.getTimezoneOffset();
      const zone = new Intl.DateTimeFormat().resolvedOptions().timeZone;
      if (!zone || !Number.isInteger(actual) || Math.abs(actual) > 14 * 60) return "unknown";
      const format = new Intl.DateTimeFormat("en-US", {
        timeZone: zone, timeZoneName: "longOffset", numberingSystem: "latn"
      });
      if (format.resolvedOptions().timeZoneName !== "longOffset") return "unknown";
      const offset = format.formatToParts(now).find(part => part.type === "timeZoneName")?.value;
      if (offset === "GMT" || offset === "UTC") return actual === 0 ? "match" : "mismatch";
      const parts = /^(?:GMT|UTC)([+-])(\d{2}):([0-5]\d)$/.exec(offset);
      if (!parts) return "unknown";
      const minutes = Number(parts[2]) * 60 + Number(parts[3]);
      if (minutes > 14 * 60) return "unknown";
      return actual === (parts[1] === "-" ? -minutes : minutes) ? "match" : "mismatch";
    } catch {
      return "unknown";
    }
  }

  function element(tag, text) {
    const item = document.createElement(tag);
    item.textContent = text;
    return item;
  }
  const labels = {match:"一致", mismatch:"不一致", unknown:"未知"};
  let result;
  const details = element("details", "");
  const check = element("button", "仅在本机检查");
  check.type = "button";
  const output = element("div", "");
  output.setAttribute("role", "status");
  details.append(
    element("summary", "浏览器环境自检（可跳过）"),
    element("p", "用于排查模拟页面的语言和日期显示差异。点击后仅在本机比较浏览器首选界面语言与日期格式语言，以及当前时区与此刻的时间偏移。原始值不上传。"),
    element("p", "默认不分享。自检后可在业务确认表单中单独勾选，仅随本次提交分享两项结果。收起自检可清除本页结果。"),
    check, output
  );
  check.addEventListener("click", event => {
    if (!details.open || !event.isTrusted) return;
    const language = compareLanguage();
    const time = compareOffset();
    result = {self_language: language, self_time: time};
    output.replaceChildren(
      element("p", "界面语言与日期格式语言 · " + labels[language]),
      element("p", "当前时区与时间偏移 · " + labels[time]),
      element("p", "仅比较主要语言，时间偏移按当前日期计算，包含夏令时。浏览器不支持时显示未知。差异可能来自个人设置，不能据此判断身份或位置。")
    );
    check.textContent = "重新检查";
  });
  function clear() {
    result = undefined;
    output.replaceChildren();
    check.textContent = "仅在本机检查";
  }
  details.addEventListener("toggle", () => { if (!details.open) clear(); });
  window.addEventListener("pagehide", clear);
  host.append(details);

  // This opt-in belongs to a single confirmation form and never to a
  // session or a retry. No name attribute: native form data excludes it.
  return form => {
    if (!details.open || !result) return null;
    const current = result;
    const label = element("label", "");
    const box = document.createElement("input");
    box.type = "checkbox";
    box.autocomplete = "off";
    box.checked = false;
    let optedIn = false;
    box.addEventListener("click", event => {
      optedIn = event.isTrusted && box.checked;
      if (!event.isTrusted) event.preventDefault();
    });
    label.append(box, "仅本次分享自检结果（可选）",
      element("p", "语言 · " + labels[current.self_language] + "　时区与偏移 · " + labels[current.self_time]),
      element("small", "随这次业务提交发送两项结果，供授权人员排查本会话的显示差异。作为低可信自报随事件留存，不用于风险评分或 AI 分析。")
    );
    form.append(label);
    return cmd => {
      const share = optedIn && box.checked && current === result && details.open &&
        cmd.request_id && !cmd.action.startsWith("workspace_") && !["list","history"].includes(cmd.action);
      optedIn = false;
      box.checked = false;
      if (!share) return cmd;
      clear();
      return {...cmd, ...current};
    };
  };
})();
