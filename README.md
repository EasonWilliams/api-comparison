# API Comparison Tool

![Go Version](https://img.shields.io/badge/Go-1.24.7-00ADD8?logo=go)
![License](https://img.shields.io/badge/License-MIT-green)

**API Comparison Tool** 是一款企业级的高性能 API 一致性校验与压测工具。专为微服务架构演进设计，无论是底层代码重构、框架迁移，还是灰度发布与生产环境的对比，它都能通过自动化的全量回归测试，精准捕获微小的数据差异与性能回退。

---

## ✨ 核心优势与特性

### 🚀 压测级并发引擎 (High-Performance Engine)
*   **自适应 Worker Pool**: 内置基于系统 CPU 核心数自动伸缩的协程池（上限 20 并发），在保证宿主机稳定的前提下榨干吞吐性能。
*   **流式处理架构**: 采用 Golang Channel 打造参数组合的**流式生成与消费管道**，彻底解决百万级测试用例带来的 OOM 危机。
*   **网络吞吐调优**: 针对单一域名的超高频并发请求，深度调优 HTTP 传输层连接池（`MaxIdleConnsPerHost`），避免 `TIME_WAIT` 堆积阻塞。
*   **SSE 实时遥测**: 基于 Server-Sent Events (SSE) 技术，Web Dashboard 实时呈现测试进度、日志流与异常告警。

### 🧠 智能 JSON Diff 算法 (Intelligent Comparator)
*   **精准容错机制**: 
    *   **Only Paths (白名单)**: 仅比对指定的 JSON 路径子树，天然屏蔽无关数据。
    *   **Ignore Paths (黑名单)**: 支持通配符（如 `data.*.timestamp`）过滤动态生成的字段。
    *   **Global / Specific Thresholds**: 支持全局或针对特定路径配置浮点数误差容忍度（如 `0.01`）。
*   **大整数防丢失**: 强制底层采用 `json.Number` 反序列化，彻底终结超长 Snowflake ID（>2^53）的静默精度截断问题。
*   **无序数组对齐**: 针对服务返回列表顺序不固定的场景，支持指定业务主键（如 `id`）进行 Hash 对齐后再做深度比对。
*   **性能衰退侦测**: 支持设定响应时间差异阈值（如 20%），快速发现隐藏的性能回退。

### 🛡️ 极致内存压榨 (Zero-Allocation & Pooling)
*   **极速比对路径 (Fast Path)**: 引入 `bytes.Equal` 字节级前置校验，对 99% 的一致性请求直接跳过 JSON 解析，**CPU 消耗降低 90%**。
*   **全链路对象池化**: 全面应用 `sync.Pool` 循环利用 HTTP IO Buffer、Diff 比较器及核心 Map，有效压制 GC 停顿（STW）。
*   **延迟装载 (Lazy Allocation)**: 仅当接口存在差异时才分配大块内存用于生成报告，结合纯内存的 LRU 淘汰策略，确保服务持续稳定。

### 🧩 灵活的场景构建
*   **笛卡尔积组合**: 支持定义多组 Query/Path 参数，工具自动进行全排列组合，达成 100% 场景覆盖率。
*   **动态数据源挂载**: 支持通过 Remote Name Table 从远端服务动态拉取测试数据，告别死板的静态配置。
*   **工作台状态记忆**: 前端自动持久化所有配置参数至 LocalStorage，刷新即刻恢复。
*   **协作式安全中断**: 支持一键中止海量测试任务，引擎自动回收协程并输出已处理进度的部分报告。

---

## 🛠️ 技术架构

项目采用前后端分离理念，但在编译时融合为**单体可执行文件 (Single Binary)**，实现极致的部署体验。

*   **Frontend**: 极客风单页应用 (SPA)，原生 HTML5/JS/CSS，零构建工具。引入 Slate/Brand 设计语言与微交互动画。
*   **Backend**: 纯血 Go (1.24.7) 打造。
    *   `internal/server`: HTTP API、SSE 流推送与 LRU 内存报告仓库。
    *   `internal/engine`: 零内存分配的流式排列组合生成器。
    *   `internal/diff`: 字节级校验 + 双指针滑动的 JSON 深度对比算法。
    *   `internal/client`: 支持 URL 预解析 (Pre-parsing) 的高并发网络池。

---

## 🚀 快速开始

### 1. 启动服务
无需复杂的依赖安装，直接运行编译好的二进制文件或通过 Go 源码启动：

```bash
go run cmd/api-comp/main.go
```
启动后，系统将自动唤起默认浏览器并打开控制台：`http://localhost:8080`。

### 2. 实战指南

#### Step 1: 环境挂载 (Configuration)
*   分别输入 Base (V1) 和 Target (V2) 服务的基地址（如：`http://prod-api` 与 `http://test-api`）。
*   配置需要测试的 RESTful 路由（支持 `{id}` 占位符）。

#### Step 2: 参数注入 (Parameters)
*   **Manual**: 添加参数并手动输入测试值（如 `1,2,3`）。
*   **Remote**: 针对需要动态关联的数据，输入上游标识（如 `marketId`），系统将自动拉取对应集合。

#### Step 3: 规则调优 (Rules)
*   **Global Num Diff**: 设置全局数值容差（如 `0.01`）。
*   **Time Diff Tolerance**: 设定允许的性能波动百分比。
*   **Array Alignment**: 填写需乱序对齐的数组路径及主键。
*   **Blacklist/Whitelist**: 精准配置需要忽略或强制比对的 JSON 路径。

#### Step 4: 点火执行
*   点击 **Run Analysis** 启动引擎。
*   在右侧 macOS 风格的终端中监控实时请求流与进度。
*   测试结束后，点击 **Download Report** 导出详尽的差异分析 JSON 报告。

---

## 📝 开发者指南

### 目录结构概览
```
api-comparison/
├── cmd/api-comp/       # 守护进程入口
├── internal/
│   ├── client/         # 网络层: Pooled Fetcher
│   ├── diff/           # 算法层: JSON 深度校验
│   ├── engine/         # 调度层: Permutation Stream
│   ├── model/          # 领域模型
│   └── server/         # 接入层: Handler, SSE, LRU Store
│       └── static/     # UI 资产 (go:embed)
└── go.mod
```

### 构建分发
Windows 平台下，直接双击 `build.bat` 即可在 `bin/` 目录下生成绿色免安装版本。

---

## 📄 License
MIT License
