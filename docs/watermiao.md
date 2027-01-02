# 水源喵 WaterMiao

水源喵是喵狐旗下的多模型 AI 网关。登录页、控制台、授权回调和用户须知共用「青岚·听泉」猫印。点击外观按钮可选「晴空」「星夜」或「跟随系统」。原有主题偏好继续生效。登录页和个人概览均可打开完整原画。

## 登录与导航

- 已绑定吾水阁的用户可通过吾水阁登录。尚未绑定的用户点「未绑定吾水阁？使用密码或 Passkey 登录」。没有启用吾水阁的站点直接展示密码和 Passkey。邀请码与账号恢复入口均在登录页。
- 在电脑上，个人侧栏按「工作台」「订阅与账务」「更多」分组。点击左上角的折叠按钮可只显示图标，再点一次展开。
- 在手机上，点左上角菜单打开导航。可直接点快捷入口，也可搜索菜单。输入关键词并按回车打开第一项，按 Esc 清除搜索，再按一次关闭菜单。
- 商城开启后，成员可从侧栏、手机菜单或头像菜单进入[卖家中心](marketplace.md)。Owner 登录后进入管理中心，可从「返回用户中心」进入个人页面。两个中心的使用统计和账务范围各自独立。

| 页面 | 电脑 | 手机 |
| --- | --- | --- |
| 登录 | [晴空](screenshots/watermiao/login.jpg) | [星夜](screenshots/watermiao/login-night.jpg) · [密码与 Passkey](screenshots/watermiao/password.jpg) |
| 个人概览 | [晴空](screenshots/watermiao/workspace.jpg) · [星夜](screenshots/watermiao/workspace-night.jpg) | [星夜](screenshots/watermiao/mobile.jpg) |
| 导航 | [折叠侧栏](screenshots/watermiao/folded.jpg) | [菜单抽屉](screenshots/watermiao/drawer.jpg) |
| 卖家中心 | [卖家概览](screenshots/seller-home-desktop.png) | [卖家概览](screenshots/seller-home-mobile.png) |
| 抽卡 | [奖池](screenshots/draw-wallet.jpg) | [十连结果](screenshots/draw-mobile.jpg) |

截图使用本地测试账户和示例数据。实际菜单取决于账号权限及站点配置。

## 升级注意事项

1. 网关与内嵌网页一同升级。保留原有域名、WebAuthn RP ID、[吾水阁回调地址](oidc.md)和 [Connect 应用 ID](connect.md)。已注册的 Passkey 仍然可用，设备上为旧凭据保存的显示名可能保持原样。
2. [用户须知 1.1](registration-notices.md)更新四份文本中的产品称谓。历史记录继续对应 [1.0 原文](registration-notices/1.0.html)。已开通的用户无需重新确认。正在开通的用户如遇版本过期提示，须重新阅读并确认新版。
3. 如果站点自行填写过交流群名称、充值说明、官方应用名称或奖池名称，请在管理中心核对显示文案。升级保留这些自定义值。新建[抽卡奖池](card-draw.md)的默认名称为「喵湖映月」。
4. 现有 API 地址、客户端配置、Key、授权范围、计费与抽卡规则保持不变。本次品牌更新无需额外的数据库迁移。
