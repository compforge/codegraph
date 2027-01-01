# Pi 首次测量

CodeGraph 1.24.7 在 [Pi 固定快照](../../projects/typescript/pi/project.toml) 上分析 290 份源码。
[四个源码根](../../projects/typescript/pi/profile.json)包括 agent 6 份、ai 233 份、schema 43 份、telemetry 8 份。
Go 1.27.2、Node 24.7.0、TypeScript 5.9.3。运行 `make setup-typescript-corpus` 和 `make test-corpus CORPUS=pi` 可复测。

## 工程上下文

Pi 的包清单包含指向构建产物的条件导出。共享的根 tsconfig 另有直接指向源码的路径。
[入口映射](../../../../docs/verifier/typescript.md#输入与独立参照)只使用配置及已纳入的文件清单。
下表来自同次运行的纯源码对照与主评测。每个分母均限于参照能够确认的仓内依赖。

| 覆盖范围 | 纯源码 | 加入工程上下文 |
|---|---:|---:|
| 跨包 Document → Symbol | 0 / 98 | 98 / 98 |
| 跨包导入 | 0 / 13 | 13 / 13 |
| 跨包引用 | 0 / 388 | 388 / 388 |
| 跨包调用 | 0 / 218 | 218 / 218 |
| 全部有向文件对 | 984 / 1,008 | 1,008 / 1,008 |
| 全部有向目录对 | 32 / 39 | 39 / 39 |

## 级别与缺口

| 检查 | 命中 | 剩余 |
|---|---:|---|
| O0 契约声明 | 6,077 / 6,078 | 匿名类表达式的构造器 |
| O1 跨文件符号对，至少 constrained | 6,394 / 6,448 | 54 对 |
| O2 引用位置与目标 | 18,818 / 18,846 | 28 处 |
| O2 调用位置与目标 | 2,806 / 2,809 | 3 处 |

首次接入时，同文件的重载函数调用额外指向两个无函数体的签名，在引用和调用上各产生两个错误的 exact 目标。
[最小案例](../../../cases/testdata/typescript/calls/function-overloads/)覆盖本地和导入两条路径。
修复后，错误 exact 目标为 0，评测可以作为回归基线。三个级别仍有缺口，文件对和目录对全部命中无法替代符号检查。

- **声明提取**。在 `packages/ai/src/api/openai-codex-responses.ts` 中，变量初始化为匿名类表达式。
  SDK 保留了构造器节点，[Frontend](../../../../internal/frontend/ecmascript/extract.go) 目前要求它的类有名称和声明身份。
- **延迟加载**。19 对跨文件依赖涉及 `(await import("./module.ts")).member`，同时对应 19 处引用和全部 3 处调用缺口。
  路径和成员名都是字面可知的。[Frontend](../../../../internal/frontend/ecmascript/dynamic_imports.go) 已处理保存到常量和解构的形式，
  后续可先检查直接读取时是否把 import 绑定交给 Compiler。
- **其他跨文件依赖**。剩余目标包括 29 个属性、5 个方法和 1 个接口，按符号对计数。
  例如 `agent-loop.ts` 中读取可选回调。后续要分别核对使用方声明归属、成员引用和调用证据。
  仅凭目标类型无法判断缺口来自 SDK、IR 还是 Pipeline。
- **同文件引用**。其余 9 处引用涉及 `event-stream.ts` 中的队列成员和 `streaming-json.ts` 中的私有字段接收者。
  另有 15 个额外引用目标，其中 9 个来自 `method_name` 推测，6 个来自 `typed_member` 约束。

本次 CodeGraph 报告有 773 条 diagnostics。独立编译器在未安装目标仓库依赖的条件下报告 647 条诊断。
两个数字的来源和分母不同，不能相加，也不能直接用来衡量漏掉的符号对。

## 回调返回的字段来源

2.76.1 与 #418 合并后的 `144990fd` 使用同一快照和评测配置。
[最小案例](../../../cases/testdata/typescript/properties/mapped-update/)保留了循环导入，让 checker 在结构等价的返回值中选中字面量键。
复测时，`transformMessages` 对 `toolCallId` 的读取恢复到跨文件声明，同名的局部键仍保留为值来源。

| 检查 | 2.76.0 | 2.76.1 |
|---|---:|---:|
| O1 跨文件符号对，至少 constrained | 6,446 / 6,448 | 6,447 / 6,448 |
| O2 引用和调用位置 | 21,655 / 21,655 | 21,655 / 21,655 |
| 额外目标 | 1 | 0 |
| 错误 exact 目标 | 0 | 0 |

O1 和 O2 仍缺 `createFauxCore → Model` 这一对。其内部已有指向 `Model` 的类型使用，
例如 `models` 的类型断言。还需独立核对这些使用位置的源声明归属。

## 重载签名的类型依赖

2.76.2 使用更新后的 [Verifier](../../../../docs/verifier/typescript.md#评分与边界) 重评 2.76.1 保留的同一份图。
`createFauxCore` 内部的两个 `getModel` 重载签名分别引用 `Model`。旧评分跳过无函数体的声明，
把这两个位置归到外层函数，产生了一个错误的预期符号对。原图已包含两条签名边。

| 指标 | 旧评分 | 新评分 |
|---|---:|---:|
| 跨文件符号对，至少 constrained | 6,447 / 6,448 | 6,463 / 6,463 |
| 其中 exact | 4,319 | 4,335 |
| 无唯一来源的跨文件位置 | 26 | 10 |

按签名分别计分后，新增 16 个可验证符号对，移除 1 个错误预期。分母净增 15。
[最小案例](../../../cases/testdata/typescript/types/signature-owners/)同时检查来源、目标和独立参照的分母。

同一快照从源码重跑后，O0、O1、O2 均通过。契约声明命中 6,079 / 6,079，
O2 绑定位置命中 21,655 / 21,655，错误 exact 和其他额外目标均为零。此次只调整评分，分析器产出的边保持不变。
