// 白色与跟随系统暂且隐藏：首帧固定黑色，不读取系统浅色偏好，避免闪白。
// 独立文件而不是内联脚本，这样面板的 CSP（script-src 'self'）不需要放开 unsafe-inline。
(function () {
  try {
    localStorage.setItem("1nas.theme", "black");
  } catch (e) {}
  document.documentElement.setAttribute("data-theme", "black");
  document.documentElement.dataset.themeMode = "black";
  document.documentElement.style.colorScheme = "dark";
})();
