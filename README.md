# API Comparison Tool

![Go Version](https://img.shields.io/badge/Go-1.24.7-00ADD8?logo=go)
![License](https://img.shields.io/badge/License-MIT-green)

**API Comparison Tool** 是一款企业级的高性能 API 一致性校验工具。它专为微服务架构设计，能够自动化地对两个不同环境（如灰度 vs 生产）或不同版本的 API 服务进行全量回归测试。通过智能的参数组合生成引擎和高并发执行框架，它可以快速发现微小的数据差异。

---

## ✨ 核心特性

### 🚀 高性能执行引擎
*   **智能 Worker Pool**: 内置自适应 Worker Pool（最大 20 并发），根据 CPU 核心数自动调整负载，支持每秒数百次的并发比对。
*   **流式处理架构**: 采用 Golang Channel 实现参数组合的**流式生成与消费**，彻底解决了大规模参数组合（百万级）带来的内存溢出问题。
*   **连接池优化**: 针对同一域名的超高并发请求，优化了 HTTP 连接池配置，避免 TIME_WAIT 堆积，榨干网络吞吐性能。
*   **SSE 实时反馈**: 通过 Server-Sent Events (SSE) 技术，在 Web 界面实时展示测试进度、日志和错误信息，告别传统轮询。

### 🧩 灵活的参数策略
*   **全排列组合**: 支持定义多个 Query/Path 参数及其枚举值，工具自动生成笛卡尔积组合，确保测试覆盖率 100%。
*   **动态数据源**: 支持从远程服务（Remote Name Table）动态拉取测试数据（如 Security ID 列表），适应动态变化的业务数据。

### 🔍 智能 JSON Diff 算法
*   **白名单/黑名单模式**: 
    *   **Only Paths (白名单)**: 仅比对指定的 JSON 路径及其子节点，屏蔽其他所有无关数据。
    *   **Ignore Paths (黑名单)**: 支持通过通配符（如 `data.items.*.created_at`）忽略特定的动态时间戳或 ID 字段。
*   **大整数防丢失**: 采用底层的 `json.Number` 解析，确保超过 2^53 的超大 ID 或序列号在比对时不会发生浮点数精度丢失。
*   **响应时间比对**: 支持设置响应时间差异百分比阈值（如 20%），快速发现性能回退问题。
*   **数组乱序对齐**: 针对 JSON 数组顺序不一致的场景，支持指定 `Key`（如 `id`）进行自动对齐后再比对。
*   **数值误差容忍**: 支持为浮点数设置精度阈值（Threshold），避免因精度丢失导致的误报。

### 🛡️ 健壮性设计
*   **随时中止与部分报告**: 支持在中途安全终止比对任务，后端会自动回收协程（Context Cancellation）并生成已处理部分的比对报告。
*   **内存自动管理 (Lazy Allocation)**: 仅在发现接口差异时才分配大块内存用于生成报告，结合精准的基于时间的 LRU 淘汰策略，保障服务连续运行不 OOM。

---

## 🛠️ 技术架构

项目采用前后端分离架构，但在部署时打包为单体应用（Single Binary）。

*   **Frontend**: 单页应用 (SPA)，原生 HTML5/CSS3/ES6，无构建工具依赖。采用极客风 Dashboard，引入现代化的 Slate/Brand 设计语言，提供极致微交互体验。
*   **Backend**: Go (Golang) 1.24.7。
    *   `internal/server`: HTTP 服务与 SSE 推送，内置报告存储与淘汰机制。
    *   `internal/engine`: 支持 Context 取消的流式排列组合生成器。
    *   `internal/diff`: 高性能 JSON 深度比对核心算法（Zero-Allocation 字符串匹配）。
    *   `internal/client`: 高并发 HTTP Client 连接池。

---

## 🚀 快速开始

### 1. 运行
直接运行编译好的二进制文件，或通过 Go 命令启动：

```bash
go run cmd/api-comp/main.go
```

启动后，浏览器会自动打开 `http://localhost:8080`。

### 2. 使用指南

#### Step 1: 基础配置 (Configuration)
*   **Service 1 & 2**: 输入两个待比对服务的基地址（例如：`http://prod-api` 和 `http://test-api`）。
*   **Route**: 输入接口路径，支持 `{id}` 形式的路径参数占位符。

#### Step 2: 定义参数 (Parameters)
*   添加接口所需的 Query 或 Path 参数。
*   **Manual**: 手动输入逗号分隔的测试值（如 `1,2,3`）。
*   **Remote**: 输入 `marketId`，工具会自动从配置的码表服务拉取对应的证券代码列表。

#### Step 3: 配置规则 (Rules)
*   **Global Rules**: 设置响应时间差异阈值（如 20%）。
*   **Array Alignment**: 如果数组返回顺序不固定，请指定用于对齐的唯一键（如 `id`）。
*   **Only Paths (Whitelist)**: 仅比对指定的字段。配置后，其他所有未匹配的字段都将被忽略。
*   **Ignore Paths (Blacklist)**: 忽略不需要比对的动态字段（如 `timestamp`, `traceId`）。
*   **Numeric Thresholds**: 允许特定数值字段存在微小差异（如 `0.0001`）。

#### Step 4: 执行与报告
*   点击 **Run** 启动比对任务。
*   观察实时终端日志和进度条。
*   如需中断，点击 **Stop**。
*   测试完成（或中断）后，若发现不一致，点击 **Report** 获取详细的差异分析报告。

---

## 📝 开发指南

### 目录结构
```
api-comparison/
├── cmd/api-comp/       # 入口文件
├── internal/
│   ├── client/         # HTTP Client & Fetcher
│   ├── diff/           # JSON Diff 算法
│   ├── engine/         # 排列组合引擎
│   ├── model/          # 数据模型定义
│   └── server/         # HTTP Handler, SSE, Store
│       └── static/     # 前端资源 (嵌入式)
└── go.mod
```

### 编译构建
Windows 环境下双击 `build.bat` 即可生成可执行文件。

---

## 📄 License
MIT
