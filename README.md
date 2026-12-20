<div align="center">

# 📧 MailCat

**现代化邮件接收与管理系统**

[![Go Version](https://img.shields.io/badge/Go-1.21+-00ADD8?style=flat-square&logo=go)](https://golang.org/)
[![Vue.js](https://img.shields.io/badge/Vue.js-3.x-4FC08D?style=flat-square&logo=vue.js)](https://vuejs.org/)
[![License](https://img.shields.io/badge/License-GPL%20v3-blue.svg?style=flat-square)](LICENSE)
[![Docker](https://img.shields.io/badge/Docker-ghcr.io-2496ED?style=flat-square&logo=docker)](https://github.com/MengMengCode/MailCat/pkgs/container/mailcat)
[![CI](https://img.shields.io/github/actions/workflow/status/MengMengCode/MailCat/docker-publish.yml?style=flat-square&label=Build)](https://github.com/MengMengCode/MailCat/actions)

</div>

---

## 📋 目录

- [✨ 功能特性](#-功能特性)
- [🔒 安全特性](#-安全特性)
- [🚀 快速开始](#-快速开始)
  - [Docker Compose 部署（推荐）](#1-docker-compose-部署推荐)
  - [Docker Run 部署](#2-docker-run-部署)
  - [源码构建运行](#3-源码构建运行)
- [☁️ Cloudflare Worker 配置](#️-cloudflare-worker-配置)
- [📡 API 使用说明](#-api-使用说明)
- [⚙️ 配置说明](#️-配置说明)
- [🔄 升级指南](#-升级指南)
- [🤝 贡献指南](#-贡献指南)
- [📄 许可证](#-许可证)

---

## ✨ 功能特性

MailCat 是一个基于 **Go + Vue.js** 的现代化邮件接收与管理系统，具有以下特性：

🔹 **轻量高效** - 基于 Go 语言开发，性能优异，资源占用低  
🔹 **现代化界面** - Vue.js 3 + PrimeVue 构建的响应式 Web 界面  
🔹 **云端集成** - 完美集成 Cloudflare Worker，实现邮件转发  
🔹 **数据持久化** - 使用 SQLite3 数据库，轻量且可靠  
🔹 **RESTful API** - 提供完整的 API 接口，支持第三方集成  
🔹 **容器化部署** - 支持 Docker 一键部署，镜像托管于 GitHub Container Registry  
🔹 **安全认证** - 双端哈希密码传输、随机 Session、速率限制  
🔹 **分页查询** - 支持大量邮件的分页浏览和管理  

---

## 🔒 安全特性

| 特性 | 说明 |
|------|------|
| **双端密码哈希** | 前端 SHA-256 哈希后传输，服务端 HMAC 安全比较，密码不明文传输 |
| **随机 Session Token** | 每次登录生成加密安全的随机 Token，不可预测 |
| **登录速率限制** | 5 次失败后锁定 15 分钟，防暴力破解 |
| **XSS 防护** | 邮件 HTML 使用 `sandbox` iframe 渲染，隔离恶意脚本 |
| **安全响应头** | 自动添加 `X-Content-Type-Options`、`X-Frame-Options`、`X-XSS-Protection` 等 |
| **请求体限制** | 10MiB 请求体大小限制（固定长度与 chunked 未知长度均完整校验），防止 DoS 攻击 |
| **CORS 收紧** | 默认禁止跨域请求 |
| **API Token 脱敏** | 管理面板仅显示脱敏后的 Token |

---

## 🚀 快速开始

### 1. Docker Compose 部署（推荐）

创建 `docker-compose.yml` 文件：

```yaml
version: '3.8'

services:
  mailcat:
    image: ghcr.io/mengmengcode/mailcat:latest
    container_name: mailcat
    restart: unless-stopped
    ports:
      - "8080:8080"
    environment:
      # API 认证令牌 - 用于 Cloudflare Worker 调用 API（请修改为安全的随机字符串）
      - MAILCAT_API_AUTH_TOKEN=your_secure_api_token_here
      # 管理员密码 - 用于 Web 管理界面登录（请修改为强密码）
      - MAILCAT_ADMIN_PASSWORD=your_secure_admin_password_here
      # 时区设置
      - TZ=Asia/Shanghai
    volumes:
      # 数据持久化 - SQLite 数据库文件
      - mailcat_data:/app/data
    healthcheck:
      test: ["CMD", "wget", "--no-verbose", "--tries=1", "--spider", "http://localhost:8080/health"]
      interval: 30s
      timeout: 10s
      retries: 3

volumes:
  mailcat_data:
    driver: local
```

启动服务：

```bash
docker compose up -d
```

✅ 服务启动后访问：**http://your-server-ip:8080**

---

### 2. Docker Run 部署

```bash
docker run -d \
  --name mailcat \
  --restart unless-stopped \
  -p 8080:8080 \
  -e MAILCAT_API_AUTH_TOKEN=your_secure_api_token_here \
  -e MAILCAT_ADMIN_PASSWORD=your_secure_admin_password_here \
  -e TZ=Asia/Shanghai \
  -v mailcat_data:/app/data \
  ghcr.io/mengmengcode/mailcat:latest
```

---

### 3. 源码构建运行

```bash
# 克隆项目
git clone https://github.com/MengMengCode/MailCat.git
cd MailCat

# 构建前端资源
cd web/frontend
npm install && npm run build
cd ../..

# 设置环境变量
export MAILCAT_API_AUTH_TOKEN=your_secure_api_token_here
export MAILCAT_ADMIN_PASSWORD=your_secure_admin_password_here

# 安装 Go 依赖并启动
go mod tidy
go run main.go
```

✅ 服务启动后访问：**http://localhost:8080**

## ☁️ Cloudflare Worker 配置

### 步骤 1：创建 Worker

1. 登录 [Cloudflare Dashboard](https://dash.cloudflare.com/)
2. 进入 **Workers & Pages** 页面
3. 点击 **创建应用程序** → **创建 Worker**

### 步骤 2：部署代码

复制 [`cloudflare-worker/worker.js`](cloudflare-worker/worker.js) 中的代码到 Worker 编辑器

### 步骤 3：配置环境变量

在 Worker 的 **设置** → **变量和机密** 中添加：

| 变量类型 | 变量名称 | 变量值 | 说明 |
|---------|---------|--------|------|
| **环境变量** | `API_ENDPOINT` | `https://your.domain.com` | MailCat 服务地址 |
| **机密** | `API_TOKEN` | `your_secure_api_token_here` | API 认证令牌 |

> ⚠️ **重要提醒**
> - `API_ENDPOINT` 必须使用完整域名（不支持 IP 或 localhost）
> - `API_TOKEN` 必须与 MailCat 服务配置保持一致
> - 强烈建议使用 HTTPS 确保数据传输安全

### 步骤 4：配置邮件路由

1. 在 Cloudflare Dashboard 中进入你的域名管理
2. 转到 **电子邮件** → **电子邮件路由**
3. 添加路由规则，将邮件转发到 Worker

### 步骤 5：测试连接

访问 Worker 域名，查看连接状态和健康检查结果。

### 原始报文传输与版本兼容

当前 Worker 以 `raw_email_base64`（并带 `raw_email_encoding: "base64"`）上传 `message.raw` 的原始字节，服务端在接收边界解码后按 MIME 解析。这样 GBK/GB2312/GB18030 等 8bit 非 UTF-8 正文不会被 Worker 端的 UTF-8 `TextDecoder` 不可逆替换为 `U+FFFD`。

不同版本的 Worker 上传内容不同：

- 上游 `338b217` 的 Worker **不上传 `raw_email`**，它发送 `body`/`html_body` 结构化字段。该 Worker 调用了 Cloudflare Email Workers 未提供的 `message.text()`/`message.html()`；实际运行会进入回退分支，把 `message.raw` 按 UTF-8 `TextDecoder` 读取后按空行粗略抽取，没有按 part 或按 `Content-Transfer-Encoding` 解码；非 UTF-8 字节在读取时已丢失，服务端无法恢复。
- 中间版本（`fdc61e4` 之后）发送 plain `raw_email` 文本：Worker 用 UTF-8 `TextDecoder` 还原字符串，非 UTF-8 字节同样已经丢失。
- 当前版本发送 `raw_email_base64`，逐字节无损。

从上游 `338b217` 升级时：

- **先升级服务端，再升级 Worker**。旧服务端不认识 `raw_email_base64`；先升级 Worker 会导致旧服务端收不到可解析的 raw。
- 新服务端继续接受旧客户端提交的结构化字段，但把它们视为**已经解码的 Unicode 文本**：`body`/`html_body` 原样保留（包括 `Content-Type: multipart/*` 的容器），不会因为类型是容器就静默清空，也不会再按原始邮件 headers 里的 `Content-Transfer-Encoding`/`charset` 二次解码；只有真正的非文本单 part 或明确 `Content-Disposition: attachment` 才按附件处理。依赖服务端解码结构化字段的客户端应改发 `raw_email` 或 `raw_email_base64`。
- 新服务端同时接受旧 Worker/中间版本 Worker 的 plain `raw_email`；两者同时存在时以 `raw_email_base64` 为准。
- 服务端在接收边界把 base64 还原为原始字节后入库，`raw_email` 列仍保存原始字节（与旧行语义一致），无需新增列或前缀标记；旧行继续按 plain `raw_email` 解析。
- 旧 Worker 若使用“首个空行后即正文”的提取方式，不识别 multipart，会把 MIME 边界和 part 头当作正文；本仓库当前 Worker 以 raw-only 方式工作，不会恢复该旧提取逻辑。
- 混合版本期间编码质量不作保证：先升级服务端再升级 Worker 可以避免新协议在旧服务端上丢失 raw，但旧 Worker 的结构化提取仍会丢失非 UTF-8 字节。
- 请求体大小：服务端限制 10MiB，并在进入业务处理前校验完整请求体：声明 `Content-Length` 的请求提前检查，未知长度（chunked）请求有界读取后检查，超限均返回 413。base64 会带来约 1/3 的体积增长，因此可接收的原始邮件上限明显低于 10MiB；一个 8MiB 的原始邮件样本会在服务端被 413 拒收。约 7.5MiB 只是按编码开销估算的近似值，不是保证值。
- 响应展示限制：`raw_email` 字段若包含非 UTF-8 原始字节，经 JSON 响应返回时会显示为 `U+FFFD`（JSON 字符串必须是有效 UTF-8）。这只是响应展示限制，数据库保存的原始字节、服务端解析得到的 `body`/`html_body` 均不受影响；新客户端上传请使用 `raw_email_base64`，展示请使用 `body`/`html_body`。

> 说明：Cloudflare Workers 真实运行时（邮件路由、`message.raw` 流式读取、`btoa`）未在本仓库 CI 中验证，上述结论来自本地 Node 测试；部署前请在 Worker 环境实测。

### 字符集、附件与历史数据

- 原始报文中的每个 MIME part 在 QP/base64 解码后按自己的 `Content-Type` `charset` 转为 UTF-8；UTF-8/ASCII 原样保留。声明了且受支持的 charset 下，非法或截断字节会使接收请求返回 `400`，不会静默用替换字符冒充成功；未知 charset 也返回 `400`。没有 raw 的结构化 `body`/`html_body` 不做这类解码（见上文契约）。
- 未声明 charset 时保持原字节兼容策略：不猜测编码、按原字节保存。若字节不是有效 UTF-8，JSON 响应中的该字段可能显示为 `U+FFFD`，但数据库内容不变。
- 单个 `application/pdf`、`image/*` 等非文本 part，以及 `Content-Disposition: attachment`（包括 `text/*` 附件）不会进入 `body`/`html_body`，原始报文仍会保存。
- 嵌套 `multipart` 最多 32 层、单封邮件最多 1000 个 part；超过上限的报文返回 `400` 且不入库，避免深层嵌套（每层都会重新扫描父级边界）或超多 part 拖垮解析。
- 常见系统字符集别名 `cp936`（→ GBK）、`cp950`（→ Big5）、`utf16`（按 BOM 判序，等同 `UTF-16`）可正常解码；其余标签按 WHATWG 列表解析。
- 接收接口的成功响应不包含原始报文（`raw_email` 字段为空），避免把接近 10MiB 的邮件内容和附件回显给调用方日志；raw 仍完整保存在数据库中。
- 历史乱码只有在 `body`/`html_body` 存在空栏位且数据库保存了完整 raw 时，才会在读取路径从 raw 补齐空栏位；已经存储的非空内容不会重新解码或批量改写。因此“存在 raw/charset”并不等于所有历史乱码都能恢复。

---

## 📡 API 使用说明

### 基础信息

- **基础 URL**：`https://your.domain.com/api/v1`
- **认证方式**：`Authorization: Bearer <token>` 请求头
- **数据格式**：JSON

> ⚠️ 兼容性变更：不接受 URL query 中的 `?token=` 认证。令牌放在 URL 中会泄露到访问日志、Referer 和浏览器历史，请统一使用 `Authorization` 请求头（缺失或错误均返回 `401`）。

### 邮件查询接口

#### 端点地址
```
GET /api/v1/emails
```

#### 认证方式

```bash
curl -H "Authorization: Bearer your_auth_token" \
     https://your.domain.com/api/v1/emails
```

#### 查询参数

| 参数名 | 类型 | 默认值 | 范围 | 说明 |
|--------|------|--------|------|------|
| `page` | integer | `1` | ≥ 1 | 页码 |
| `limit` | integer | `20` | 1-100 | 每页数量 |

#### 使用示例

**默认查询（第1页，20条）**
```bash
curl -H "Authorization: Bearer your_auth_token" \
     "https://your.domain.com/api/v1/emails"
```

**分页查询（第2页，50条）**
```bash
curl -H "Authorization: Bearer your_auth_token" \
     "https://your.domain.com/api/v1/emails?page=2&limit=50"
```

**获取单封邮件详情**
```bash
curl -H "Authorization: Bearer your_auth_token" \
     "https://your.domain.com/api/v1/emails/1"
```

#### 响应示例

```json
{
  "emails": [
    {
      "id": 1,
      "from": "sender@example.com",
      "to": "recipient@yourdomain.com",
      "subject": "欢迎使用 MailCat",
      "body": "这是邮件的纯文本内容",
      "html_body": "<p>这是 <strong>HTML</strong> 格式的邮件内容</p>",
      "headers": "{\"Content-Type\":\"text/html; charset=utf-8\",\"Date\":\"Mon, 01 Jan 2025 12:00:00 +0000\"}",
      "received_at": "2025-01-01T12:00:00Z",
      "created_at": "2025-01-01T12:00:00Z"
    }
  ],
  "pagination": {
    "total": 150,
    "page": 1,
    "limit": 20,
    "total_pages": 8
  }
}
```

#### 错误响应

```json
{
  "error": "Unauthorized",
  "message": "Invalid or missing authentication token",
  "code": 401
}
```

---



## ⚙️ 配置说明

### 环境变量

| 变量名 | 必填 | 默认值 | 说明 |
|--------|:----:|--------|------|
| `MAILCAT_API_AUTH_TOKEN` | ✅ | - | API 认证令牌（Cloudflare Worker 使用） |
| `MAILCAT_ADMIN_PASSWORD` | ✅ | - | 管理员登录密码 |
| `MAILCAT_SERVER_PORT` | ❌ | `8080` | 服务监听端口 |
| `MAILCAT_SERVER_HOST` | ❌ | `0.0.0.0` | 服务监听地址 |
| `MAILCAT_DATABASE_PATH` | ❌ | `./data/emails.db` | SQLite 数据库文件路径 |
| `TZ` | ❌ | `UTC` | 时区设置，建议 `Asia/Shanghai` |

### 配置文件

项目也支持通过 [`config/config.yaml`](config/config.yaml) 进行配置（环境变量优先级更高）：

```yaml
server:
  port: "8080"
  host: "0.0.0.0"

database:
  path: "./data/emails.db"

api:
  auth_token: ""  # 建议通过环境变量 MAILCAT_API_AUTH_TOKEN 设置

admin:
  password: ""  # 建议通过环境变量 MAILCAT_ADMIN_PASSWORD 设置
```

> ⚠️ **安全提醒**：请勿将真实的 Token 和密码提交到版本控制中，推荐使用环境变量或 `.env` 文件。

---

## 🔄 升级指南

### 从旧版本升级

MailCat 保证**数据库格式向后兼容**，升级不会影响已有数据。

**Docker 用户：**

```bash
# 拉取最新镜像
docker pull ghcr.io/mengmengcode/mailcat:latest

# 重新创建容器（数据卷自动保留）
docker compose down
docker compose up -d
```

**源码用户：**

```bash
git pull origin main
cd web/frontend && npm install && npm run build && cd ../..
go mod tidy
go build -o mailcat .
```

### 注意事项

- ✅ 数据库 SQLite 文件兼容，**无需手工迁移**：启动时会自动在同一个事务中执行 `PRAGMA user_version` 0→1 的主题解码迁移（已有行的 subject 会被原地更新一次，失败整体回滚）。这是“无需手工操作”，并非“没有数据迁移”
- ✅ 旧行 plain `raw_email` 仍按原文解析
- ✅ 现有 Cloudflare Worker 配置（`API_ENDPOINT`/`API_TOKEN`）无需修改
- ⚠️ **兼容性变更**：API 认证已移除 URL 参数传 Token 的方式（`?token=` 现在返回 `401`），请改用 `Authorization: Bearer <token>` 请求头
- ⚠️ Worker 上传格式新增 `raw_email_base64`：混合版本升级时请先升级服务端，再升级 Worker（详见 [原始报文传输与版本兼容](#原始报文传输与版本兼容)）

---

## 🤝 贡献指南

我们欢迎所有形式的贡献！

### 开发环境搭建

1. **克隆项目**
   ```bash
   git clone https://github.com/your-repo/mailcat.git
   cd mailcat
   ```

2. **后端开发**
   ```bash
   go mod tidy
   go run main.go
   ```

3. **前端开发**
   ```bash
   cd web/frontend
   npm install
   npm run dev
   ```

---

## 📄 许可证

本项目基于 [GNU General Public License v3.0](LICENSE) 开源协议发布。

---

<div align="center">

**⭐ 如果这个项目对您有帮助，请给我们一个 Star！**

Made with ❤️ by MailCat Team

</div>