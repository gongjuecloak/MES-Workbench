// momfaq 已移除 Service Worker（SW 缓存多次造成旧页面劫持 / 登录没反应）。
// 这个文件只做一件事：老用户浏览器里残留的旧 SW 更新到它之后，
// 清空所有缓存并自我注销，之后浏览器恢复直连服务器、永远拿最新页面。
self.addEventListener('install', function () { self.skipWaiting(); });
self.addEventListener('activate', function (e) {
  e.waitUntil(
    caches.keys()
      .then(function (keys) { return Promise.all(keys.map(function (k) { return caches.delete(k); })); })
      .then(function () { return self.registration.unregister(); })
  );
});
