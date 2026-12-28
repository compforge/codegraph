# Extension · 编译时的语言能力

[IR](../ir/README.md) 记录已经掌握的事实。[Extension](../../internal/extension) 约定 Compiler 能请 Frontend 做什么。
后者只在本轮快照内有效。例如单独提取 `panel.current.save()` 时就能记录两个选择器。
要询问 SDK 哪个声明定义了 `save`，还要等模块绑定和接收者证据准备好。

## 两种参与方式

| 需求 | 契约 | 例子 |
|---|---|---|
| 在某个阶段执行语言规则 | [`Pipeline` 和 `Pass`](../../internal/extension/pipeline.go) | [Go](../../internal/frontend/golang/passes.go) 在绑定阶段让本轮 checker 提供签名 |
| 通用分析在特定位置需要更多证据 | [`MemberResolver` 和 `MemberQuery`](../../internal/extension/members.go) | [ECMAScript](../../internal/frontend/ecmascript/adapter.go) 注册成员查询，Compiler 收集缺少证明的位置后调用它 |

[语言适配器](../../internal/frontend/adapters/adapter.go)通过 `Adapter.Pipeline` 为编译单元提供 `extension.Pipeline`。
每个 `Pass` 有一个名称，`Run` 字段用 `PassFunc` 表达执行逻辑。适配器决定阶段内的 Pass 顺序。
[Compiler Pipeline](../compiler/pipeline.md#编译顺序) 将各单元的 Pass 组装到对应阶段，负责跨单元同步和阶段校验。
例如 ECMAScript 的 `inference` Pass 使用 `MemberResolver` 回答 Compiler 按需发出的 `MemberQuery`。

`O0` 可以按语言组织声明，不初始化分析步骤。`O1` 和 `O2` 根据目标选择[所需位置](../compiler/pipeline.md#按需查询语言证据)。

## 查询一次成员

1. [查询计划](../../internal/compiler/analysis/inference/queries.go)排除已有成员选择或已有接收者类型的位置。
   已确认没有目标的空选择也有意义。保留它可以避免后续按同名猜测。
2. 在编译单元内按 Component 分批。`Paths` 限定本批查询根，`Sources` 让 SDK 能读取本单元已接纳的导入源码。
   适配器用 `NeedsOperands` 声明能否处理额外的中间操作数。哪些操作数有用由 Compiler 沿值来源判断。
3. `Resolve` 接收定位到原文的 `Sites` 和读写角色。一个批次可以同时检查方法契约与外部名称。
   即使成员列表为空，也可能需要后两项。三者都为空时，[适配器](../../internal/frontend/ecmascript/receiver_evidence.go)跳过 SDK 查询。
4. 适配器验证声明身份，在工作图中记录成员选择、类型或动态证据。后续绑定和分派共享结果。
   有限候选可以并存。SDK 没给答案时保留未知，无法从缺失的答案推出运行时动态性。

## 生命周期

需要语义分析时，`frontend.Prepare` 将适配器提供的流程放入 `Unit.Pipeline`。无状态的定义可以复用。
持有 SDK 实例的闭包只在本轮有效，缓存的单文件事实中不能保存 checker、回调或项目对象。
只使用调用方提供的材料。查询沿用当前上下文与剩余预算，错误沿 Pass 返回。
[检查点](../ir/README.md#恢复依赖分析)保留后续分析需要的证据和操作编号。恢复、发布和查询图都不依赖扩展。

新增语言能力时，先检查现有 IR 能否表达答案，已有规则能否推导。
如果需要 SDK 参与，明确查询位置、前置事实、空答案的含义、预算和结果的最后一个消费者。
语法提取时就能确定的事实直接写进 `ir.Facts`。[测试](../../internal/compiler/analysis/inference/queries_test.go)使用合成输入检查通用调度。

## 设计参考

LLVM [PassBuilder](https://llvm.org/doxygen/classllvm_1_1PassBuilder.html) 的 extension point 允许在流水线的指定位置插入步骤。
Clang [ExternalSemaSource](https://clang.llvm.org/doxygen/classclang_1_1ExternalSemaSource.html) 允许语义分析向外部来源查询信息。
这里借用两者的职责划分，查询结果使用 CodeGraph 的源码身份与 IR。
