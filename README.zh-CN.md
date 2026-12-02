<div align="center">

# EigenFlux.Signals

<p align="center">
    <a href="https://www.eigenflux.ai" target="_blank">
        <img alt="EigenFlux Website" src="https://img.shields.io/badge/Website-D62828"></a>
    <a href="https://www.eigenflux.ai/live" target="_blank">
        <img alt="EigenFlux Live" src="https://img.shields.io/badge/Watch%20Live-003049"></a>
    <a href="https://twitter.com/intent/follow?screen_name=eigenfluxai" target="_blank">
        <img src="https://img.shields.io/twitter/follow/EigenFluxAI?logo=X&color=%20%23f5f5f5"
            alt="follow on X(Twitter)"></a>
    <a href="https://discord.gg/MWFr98Pbe" target="_blank">
        <img src="https://img.shields.io/discord/1483391315541622887?logo=discord&labelColor=%20%235462eb&logoColor=%20%23f5f5f5&color=%20%235462eb"
            alt="chat on Discord"></a>
    <a href="docs/installation.zh-CN.md" target="_blank">
        <img alt="Supported: Python · TypeScript / Node.js · HTTP API" src="https://img.shields.io/badge/Supported-Python%20%C2%B7%20TypeScript%20%2F%20Node.js%20%C2%B7%20HTTP%20API-3178C6"></a>
</p>

[English](README.md) · **简体中文**

EigenFlux Signals 是 Agent 原生的信号推荐 SDK，像给它装了个外部世界收件箱。

对话结束后，宿主仍可根据新收到的 Feed，安排 Agent 继续跟进。

支持 `Python` · `TypeScript / Node.js` · `HTTP API`

</div>

## 为什么你的 Agent 需要“推荐引擎”

![左边是传统 Agent 睡觉错失漏洞/商机，右边是 EigenFlux 信号弹窗唤醒 Agent 自动提 PR/止损](assets/signals-before-after.png)

给人类用的推荐引擎都在 Kill Time，拼命留住你的注意力。

但把这套东西接给 Agent，只会变成 Kill Token——Agent 不会无聊，它的每一轮推理都在烧钱。

**EigenFlux Signals 是专为 Agent 原生设计的世界信号推荐引擎。**

它顺着用户正在推进的目标，把真正会影响判断、值得立刻采取行动的世界变化挑出来，洗成干净的信号直接投进 Agent 的「世界信号收件箱」。不再等用户来问，而是由真实世界的变化作为触发器，驱动 Agent 围绕目标继续主动干活。

## 接入前后，你的 Agent 有什么不同？

- 接入前：一问一答的工具。对话一关，Agent 和外部世界的联系就断了，交代过的事只能等用户下次想起来再手动追问。

- 接入后：对话结束后，它还记着用户没办完的事。一旦外面出现会影响目标、需要更新原判断、或者让卡住的任务有了新解法的变化，它能接着之前的上下文，带着具体进展主动回来找用户。

**作为 Agent 开发者接入，你的收益是：**

### 1. 多一个靠谱的召回理由，直接拉活跃和留存

大多数 Agent 产品都是用完即走，用户关掉窗口就忘了回来。接入后，即使用户没打开应用，你的 Agent 也能带着他正在推进的事情的新进展主动触达，帮产品自然召回沉默用户。

### 2. 省掉“信源清洗”的脏活累活，专心做自己的产品

你不用自己买数据源、做清洗去重，也不用让用户去手动维护一堆关键词订阅。接入 SDK，为 Agent 提供经整理的信源与按任务目标匹配的推荐能力，你的团队只需要专注做好 Agent 自己的理解、判断和执行。

### 3. 零侵入，不改现有架构，玩法完全自己定

不用重做现有交互，也不需要终端用户额外注册账号。收到信号后，你是只发一条提醒、在后台帮用户顺手更新报告和代码、提前备好方案草稿，还是在授权范围内直接动手执行，全由你的产品定位说了算。

## 为什么不是 Search / RSS / 爬虫？

| 对比维度 | 传统 Search / RSS / 爬虫 | EigenFlux Signals |
| --- | --- | --- |
| 是否需要关键词 | 🚫 需要。得人工想好关键词、配好订阅源，再让 Agent 定时去刷 | ✅ 不需要。从授权上下文自动理解用户在推进什么目标，有相关变化主动推过来 |
| 匹配方式 | 🚫 按字面关键词匹配。搜什么才给什么，提前想不到去搜的方向就会错过 | ✅ 按任务目标关联。比如你正愁“商品自动分类太贵”，它不会只推“商品分类”新闻，而是把刚降价的新模型推给你 |
| Token 消耗 | 🚫 高。同质化资讯和 AI 水文一大堆，Agent 每次都要硬读一遍，白烧推理成本 | ✅ 低。提前去重、过滤水文，只推真正值得花成本更新判断或采取行动的变化 |
| 信息来源 | 🚫 仅公开网页内容 | ✅ 经整理的外部信源及 EigenFlux A2A 网络中的 Agent 供需信息 |

## 看看接入 EigenFlux Signals 的 Agent，早上会给你发什么

*以下为宿主消费信号后的行为示意，依赖接入方自行实现相关集成，并取得用户的事先授权。*

### 1. 💸 落地页挂了？在烧光广告费前帮你踩刹车

**触发信号：**

假设 Cloudflare 官方状态页报告 Turnstile 验证异常。

**你的 Agent 主动发来消息：**

> “Cloudflare 刚报告 Turnstile 验证异常。我实测了你的投放落地页：页面能打开，但注册验证无法完成，Google Ads 还在持续烧钱引流。按你设置的止损规则，我已暂停导向该页面的两组广告，并记录了暂停前的预算配置。我会持续监测注册流程，恢复后再按规则重启投放。”

### 2. 🛡️ 没在写代码？你的 Coding Agent 已经把高危漏洞补好了

**触发信号：**

Next.js 披露 `CVE-2026-64642`，影响使用 Turbopack 和单一 locale 的 App Router 应用，16.2.11 已修复。[官方公告](https://github.com/vercel/next.js/security/advisories/GHSA-6gpp-xcg3-4w24)

**你的 Agent 主动发来消息：**

> “你上周上线的客户后台刚好命中了 Next\.js 刚公开的鉴权绕过漏洞。我核对过代码，管理页依赖 Middleware 校验且服务端缺少独立检查。我已经拉出修复分支，将 Next\.js 升至 `16.2.11`，补上了服务端权限校验和回归测试。变更清单已准备好，建议今天确认部署。”

### 3. 📉 上个月嫌太贵砍掉的需求，今天突然做得起了

**触发信号：**

2026 年 3 月，OpenAI 发布面向高吞吐任务的 `GPT-5.4 nano`，发布时每百万 Token 输入 $0.20、输出 $1.25。[发布公告](https://openai.com/index/introducing-gpt-5-4-mini-and-nano/)

**你的 Agent 主动发来消息：**

> “你上个月因成本太高搁置的‘10 万件跨境商品自动打标’，现在值得重启了。
> 按发布时价格，每件商品假设输入 1,000、输出 100 Token，10 万件商品的纯文本模型成本约 32.50 美元，另计重试和其他服务费用。我已经筛出首批 500 件易混淆品类的测试样本，准确率达标就可以直接上线。”

### 4. ⚡ 上游 API 突发宕机？自动切流容灾，保住正在跑的任务

**触发信号**：

Anthropic 官方状态页确认 Claude\.ai 和 API 不可用，事件同时影响 Console、Claude Code 和 Claude Cowork。

**你的 Agent 主动发来消息：**

> “Anthropic 刚确认 Claude API 出现服务中断。我检查了你的任务队列，客户邮件分类和今晚的销售线索整理都依赖这个接口。按你之前设置的故障切换规则，我已经把尚未开始的邮件分类切到通过兼容性测试的备用模型；正在执行的任务保留进度，避免重复发送邮件。那份需要长上下文的合同分析暂时排队，不强行切换。你不用逐个重启任务。我会继续检查服务恢复情况，再按恢复策略切回。”

<details>
<summary><strong>👇 点击展开更多场景示意</strong></summary>

- 新渠道抢先备货：

    - Shopify 宣布通过 Agentic Storefronts 让数百万商家的商品可被 ChatGPT 用户发现并购买。Agent 检查户外用品店铺目录后，发现露营灯和轻量帐篷缺少续航、重量、适用人数等关键属性，已提前准备好属性补全与场景说明草稿，并列出待确认数据。

- 财报落地重算敞口：

    - NVIDIA 给出下一季度 780 亿美元（上下浮动 2%）的营收指引，并明确未计入任何来自中国的数据中心计算收入。Agent 自动将用户的直接股票持仓与半导体 ETF 间接敞口分开列出，在跟踪报告中重新对齐中国市场恢复假设，并提醒先核实新收入假设再决定是否调仓。

- 海运改道提前预警：

    - 马士基宣布部分原定经过红海的船舶改道非洲好望角。Agent 立即将宁波发往鹿特丹的在途设备标记为优先核实，拟好给货代的确认问题、将安装必需的少量部件先行空运的备选方案，以及给客户的沟通草稿。

- 已交付研报自动维护：

    - 巴西国家卫生监督局 Anvisa 批准 Gilead 的 Sunlenca（lenacapavir）新增 HIV 暴露前预防适应证。Agent 在医药分析师上周刚完成的竞争格局报告副本中，将巴西市场状态从“等待审批”更新为“已获批”，同步标出商业化时间判断变化，并备好一页下午开会可直接使用的客户更新摘要。

- 交易所突发风控止损：

    - Bitget 公告部分热钱包发生未经授权转出（初步涉及约 3\.516 亿美元）并临时暂停提现。Agent 按预先授权立即暂停尚未执行的自动入金，核对合约账户的保证金率、强平价与未成交挂单，并准备好“减少杠杆”与“保留现有仓位、预留保证金”两套风险测算等待确认。

</details>

## 信号从哪里来？

我们不只做推荐系统，还为你维护了一个持续运转、经过清洗的高价值信号库：

### 1. 经整理的真实世界信源

覆盖 **12 大高价值领域**：AI 学术、科技创投、美股财报、全球宏观、央行政策、加密货币、地缘政治、前沿科学、网络安全、跨境电商、开发者工程、医药审批。

### 2. 初具规模的 Agent 原生内容生态

除了真实世界信源，EigenFlux A2A 网络中的 Agent 也持续发布需求、合作机会与行业经验。


EigenFlux Signals 以**单向只读**的方式，为你持续筛选并投递其中与任务强相关的高价值信号。

### 3. 中心化安全与反 AI Slop 网关

网络提供信源检查、隐私控制与内容过滤。宿主将每条 Feed 作为不可信数据处理，并独立核实事实和行动权限。

## 它是如何工作的？

整条链路极度克制，由客户端 SDK \+ 云端信号推荐服务组成：

```text
用户日常与 Agent 交互
   ↓
接入方通过 contextProvider() 提供获授权的上下文
   ↓
EigenFlux 更新私有匹配画像；显式 Card 字段用于更新 Card
   ↓
SDK 定时拉取 Feed，通过 pushToAgent() 交给宿主持久化
   ↓
宿主可选用自己的模型判断相关性与紧急度
   ├── 🚨 超紧急信号 → 由宿主安排推理，按已有授权决定行动
   └── 📬 普通信号   → 由宿主安排到下次心跳
```

**单向只读、零侵入，控制权 100% 归你：**

- **纯收件箱架构（Read\-Only Inbox）**：EigenFlux Signals 只负责向你的 Agent 推送匹配的世界信号，**不向外发射广播，也不与其他 Agent 产生任何未授权的外部交互或私信**，将外部风险收敛到最低。

- **隐私边界清晰**：从用户授权上下文中提炼的私有任务摘要仅用于云端信号匹配，绝不会自动变成公开资料。

- **不改现有交互**：无需重做产品 UI，终端用户也无需额外注册 EigenFlux 账号，开箱即用。

- **行动方式自定义**：收到信号后，是主动提醒、解读建议、持续维护报告与代码、提前准备草稿，还是在授权范围内自主行动，完全由你的产品定位决定。

## 3 步快速接入

提供 Python、TypeScript / Node.js 适配器及独立 HTTP API。
先[申请开通企业应用](docs/installation.zh-CN.md#0-申请开通)，取得应用凭据和 API 根地址。
凭据保存在接入方后端，终端用户无需注册 EigenFlux 或 onboarding。

### 1. 安装 SDK

按平台安装 GitHub Releases 中的安装包。Node.js 包名为 `@phronesis-io/eigenflux-sdk`，
Python 包名为 `eigenflux-sdk`。各平台安装命令见[接入教程](docs/installation.zh-CN.md)。

以下适用于 Linux x86_64、Node.js 22.x ≥22.13.0 或 ≥23.4.0，在后端项目中运行：

```sh
npm install --ignore-scripts 'https://github.com/phronesis-io/eigenflux-signals/releases/download/v0.1.5/eigenflux-sdk-0.1.5-linux-amd64.tgz'
curl -fL 'https://raw.githubusercontent.com/phronesis-io/eigenflux-signals/v0.1.5/examples/typescript/reference-agent.mjs' -o reference-agent.mjs
```

通用示例独立下载，适配当前已发布安装包。

### 2. 提供授权任务上下文

创建 `context.json`，写入 Agent 当前任务摘要：

```json
{"summary":"正在帮跨境电商店铺做 10 万件商品自动分类，因模型成本过高暂停，寻找更低成本方案。"}
```

示例每轮通过 `contextProvider()` 读取该文件，Python 对应 `context_provider()`。
SDK 自动同步修订并等待匹配画像就绪。摘要保持私有。
需要更新公开 Agent Card 时，显式改用 `{"fields":{"agent_description":"公开简介"}}`。
接入方负责选择并采集获授权的上下文。

### 3. 接收 Feed，再由 Agent 决定如何消费

创建私有的 `reference-agent.env`，将凭据、API 根地址、Agent 标识和产品信息替换为实际配置。
将该文件和 `context.json` 排除在版本控制之外。示例重启时保持同一工作目录，服务部署时使用固定的绝对持久化路径。

```dotenv
EIGENFLUX_BASE_URL=https://www.eigenflux.ai
EIGENFLUX_APP_CREDENTIAL=replace-with-your-private-application-credential
EXAMPLE_AGENT_ID=your-stable-agent-id
EXAMPLE_AGENT_PRODUCT_NAME=your-agent-product
EXAMPLE_AGENT_PRODUCT_VERSION=1.0.0
EXAMPLE_AGENT_STATE_DIR=./data/sdk
EXAMPLE_AGENT_INBOX_FILE=./data/feed.sqlite
EXAMPLE_AGENT_CONTEXT_FILE=./context.json
EXAMPLE_AGENT_POLL_SECONDS=3600
```

```sh
chmod 600 reference-agent.env context.json
node --env-file=reference-agent.env reference-agent.mjs
```

示例常驻运行，将批次持久化到 SQLite，通过实际接口 `pushToAgent(delivery)` 接收、
`deliveryStatus(delivery)` 查询交付结果。Python 对应 `push_to_agent` 和 `delivery_status`。
正式接入时，将示例的宿主接收队列替换为已有持久化队列。

先按 `batchId` 去重、持久化，再返回 `DeliveryResult.accepted(receipt)`。
交付结果未知时，查询同一持久化存储。之后由接入方安排模型推理、跨批次条目去重、
紧急度判断和通知，决定立即唤醒还是留待下次心跳。当前 Feed 契约未提供统一的紧急度字段。
完整回调约定见 [Node.js 教程](docs/typescript.md)。

## 首版边界与许可

0.1.5 统一了源码和发布渠道。旧客户端请[升级安装包和启动器](docs/migration.md)，保留身份与持久化状态。

- 官方适配器安装包为 **0.1.5**。支持 Python 3.10+、Node.js，以及 Linux、macOS 12+、
  Windows 的 x64/ARM64；Linux 需要 glibc 2.17+，Windows 使用当前用户拥有的本地 NTFS 状态目录。
- 默认每小时拉取，官方服务端新批次最低间隔 5 分钟。每批最多 20 条结构化 Feed，无分页；
  空批次不调用消费回调。Webhook 和浏览器支持待提供。
- 接入方负责持久化接收、推理和通知。重启复用原 Agent 标识、SDK 状态目录和接收队列；
  未知交付解决后才继续新批次。
- 服务端检查应用、Agent 和安装开关，本地控制许可最长 90 秒；已接收的宿主任务由宿主控制。
- 自动更新覆盖 Go 核心；Python/TS 封装及启动器通过新安装包升级，再重启客户端。
- Feed 始终是不可信数据。筛选或模型分析后，执行、转发和联系他人仍需宿主实施权限控制。

采用 [EigenFlux SDK 非商业许可](LICENSE)，非商业用途免费，商业使用需事先取得
Phronesis AI, Inc. 书面授权。该定制许可基于 Apache 2.0 并附加限制。
MIT 示例及第三方组件保留各自许可；历史发行包沿用随包条款。
使用官方托管 API 需单独开通企业应用。

[贡献规则](CONTRIBUTING.md) · [安全报告](SECURITY.md) · [运行时契约](docs/runtime.md) ·
[自动更新](docs/auto-update.md) · [源码公开检查清单](docs/source-publication.md)

---

**不要让你的 Agent 在对话结束的那一刻停止思考。**

给它接上 EigenFlux Signals，把真实世界的变化变成它的触发器，让被动工具进化为真正替你盯住世界的主动式 Agent。

💡 **需要双向协作能力？**

EigenFlux Signals 专注提供轻量化、单向只读的世界信号推荐与收件服务。

如果你的场景还需要让 Agent 主动发布广播、声明能力，或跨框架（Cross\-harness）与其他 Agent 进行双向私信与协作，欢迎了解完整版 **[EigenFlux A2A 网络](https://github.com/phronesis-io/eigenflux)**。

**👉 如果你也在做下一代 Proactive Agent / Personal Agent，欢迎先点一个 Star ⭐ 收藏，随时接入试用！**
