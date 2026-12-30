# 管理页回归

在本目录安装测试依赖并使用本机 Google Chrome。

~~~sh
npm ci
npm test
~~~

也可以通过 NODE_PATH 加载外部安装的 Playwright。设置 HUILIU_CHROME 可指定 Chromium 可执行文件。测试截图默认写入系统临时文件夹，HUILIU_QA_OUTPUT 可指定源码树以外的输出位置。

默认测试使用浏览器模拟数据，覆盖桌面端只读状态、弹窗命令、会话失效、表单保护、日志和防火墙交互。所有请求由 Playwright 拦截，不连接现场设备。

运行 npm run test:live 可追加 macOS 隔离联调。请用绝对路径设置以下变量。

- HUILIU_QA_RELAY 指向从 src 目录编译出的 macOS 测试程序。
- RELAY_TEST_MTX 指向本机 MediaMTX。
- RELAY_TEST_FFMPEG 指向本机 FFmpeg。

联调会用临时目录运行主程序和守护进程。模拟通道按停用状态保存。测试只用合成数据，请勿提供真实账号或配置。录像机表单验证需要一张具有局域网 IPv4 的网卡。
