# Invar 文档索引

> **Code evolves. Architecture holds.**

本目录维护 Invar 的**实战用户指南系列（11 章）**、`v1.0` 定稿架构设计、声明式契约规范，以及“Nora × Invar”双阶段全景落地蓝图。

## 实战用户指南（推荐入门与日常查阅）

| 文档 | 内容与职责 |
|---|---|
| **[Invar 实战用户指南总览（01–11 章）](guide/README.md)** | 面向 Go / 云原生与 AI Coding 工程师的 11 章全栈实战手册：覆盖安装与四段式工作流、Web/RPC（HTTP/Gin/Echo/gRPC/Kratos）、多服务 Blueprint、异步 JobServer、MQServer、kubectl 风格 CLI、MCP 服务、聚合 APIServer、Controller-Manager、Kubernetes Operator、以及三层架构记忆与 CI 确定性门禁体系 |

## 正式设计文档

| 文档 | 内容与职责 |
|---|---|
| [Invar 总体架构设计 (`v1.0`)](invar-architecture.md) | Grok Bot 六大工程洞察、**参考 `harness` 六大子系统与 Slot-Based 架构的纯净极简自研方案**、语言无关 `ProjectGraph IR`、八大硬核治理机制及演进路线图 |
| [Harness 填空式代码架构深度拆解](harness-scaffold-anatomy.md) | 实测解剖本地 `harness create` 六大原型（WebServer/DeclServer/Controller-Manager/Operator/MCPServer/CLITool-JobServer）、`PROJECT` 状态机、两类增量接线机制、**90% 固定基建 vs 10% LLM 填空槽位**及 Invar Day-2 闭环升维 |
| [架构契约、范式包、行为地图与报告规范 (`v1alpha1`)](contracts-and-schemas.md) | `.invar/` 与 `~/.invar/` 完整 Schema、`Config`、`ArchitectureMap`、`PatternPack`（含 `editableSlots`/`protectedPlumbing`/`fillSlots`）、`ConventionCard`、`FeatureMap`、`ArchDiffReport` 与 `Report` 协议 |
| [Nora × Invar 双场景全景规范](dogfooding-nora.md) | **场景一（当下：用 Invar 完善与扩建 Nora 自身）** + **场景二（成型后：Nora 作为自主 Coding Agent 平台内置 Invar 交付任意业务需求）** 全流程闭环与自举验收矩阵 |
