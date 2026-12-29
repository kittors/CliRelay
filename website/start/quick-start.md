# 快速开始

四步，大约十分钟：装起来、接一个 AI 账号、建一个用户、发出第一条请求。需要一台装了 Docker 和 Docker Compose 的机器。

<Flow name="how" />

## 1. 装起来

```bash
git clone https://github.com/kittors/CliRelay.git
cd CliRelay
docker compose up -d
```

这会启动 CliRelay、PostgreSQL 15、Redis 7 和更新器。第一次启动时，`clirelay-init` 会生成 `.env` 和 `config.yaml`，里面的密码和密钥都是随机的。

::: tip Linux 上写不进去？
容器用 `10001:10001` 这个用户运行。挂载目录的属主不对时，先执行：

```bash
sudo chown -R 10001:10001 auths logs data
```
:::

看一眼管理员密码：

```bash
grep CLIRELAY_ADMIN_PASSWORD .env
```

用浏览器打开 `http://你的主机:8317/manage`，登录进去。

<Shot name="login" alt="后台的登录框">

1. **用户名**：填 `admin`。
2. **密码**：填刚才看到的那一串。

</Shot>

## 2. 接一个 AI 账号

CliRelay 自己不生产模型，要接上你的 Claude、ChatGPT 这类账号才有得用。打开左边菜单「上游接入」→「AI 账号」，点右上角「添加 AI 账号」。

<Shot name="account-add" alt="添加 AI 账号的弹窗">

1. **选一家**：你有哪家的订阅就选哪家。
2. **去登录**：会打开那家的登录页，登录并同意授权。
3. **跳到打不开的页面是正常的**：把地址栏里的整段地址复制下来。
4. **贴回这里**：贴上就自动完成，账号会出现在列表里。

</Shot>

手里只有 API Key、没有订阅的，去「AI 供应商」里填 Key。更多接法见[接入上游](/admin/upstreams)。

## 3. 建一个用户

刚装好时一把 Key 都没有，谁也用不了。给自己（或者别人）建一个：「门户与用户」→「门户用户」→「新建门户用户」，填个昵称就能保存。

<Shot name="portal-user-created" alt="建好之后弹出的账号信息">

1. **门户地址**：用浏览器打开它，能看还剩多少额度。
2. **密码**：只显示这一次，第一次登录会要求改掉。
3. **初始 API Key**：下一步就要用它，先复制下来。
4. **复制邀请信息**：给别人建的，点它，把整段发给对方。

</Shot>

## 4. 发出第一条请求

把下面的 Key 换成刚才复制的那一把。模型名填「模型广场」里列出来的：

```bash
curl http://localhost:8317/v1/chat/completions \
  -H "Authorization: Bearer sk-你的Key" \
  -H "Content-Type: application/json" \
  -d '{"model": "gpt-5.6-sol", "messages": [{"role": "user", "content": "你好"}]}'
```

有回复就成了。打开「运行观测」→「请求日志」，第一行就是它。

<Shot name="logs" alt="请求日志页面">

1. **看哪几天**：刚发的在「今天」里。
2. **只看失败的**：报错时点这里。
3. **筛选**：按人、按模型、按账号找。
4. **点开一行**：能看到走了哪个账号、用了多少、花了多少钱。

</Shot>

## 接下来

- 把 Claude Code、Codex 接上：[接入工具](/use/tools)
- 弄清几种账号的区别：[谁用什么登录](/start/people)
- 给同事开后台：[后台成员与角色](/admin/roles)
- 对外提供服务之前：[生产检查清单](/deploy/production-checklist)
