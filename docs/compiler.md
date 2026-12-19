# 从源码到 Symbol Graph

## 设计理念

**CodeGraph 的目标是用一套共享的 IR 和 Semantic Analysis Pipeline，把多种语言的源码编译为依赖图。**
和生成机器码的编译器一样，CodeGraph 需要理解程序。Frontend 提取语法、作用域和源码位置，
Semantic Analysis 解析名称，沿控制流追踪值，推导类型并确定调用目标。目标产物决定了需要保留哪些信息。

例如，面向 Linux 的原生工具链可以把程序降为机器指令，再由链接器生成 ELF 可执行文件。
CodeGraph 的 Backend 将语义事实投影为带源码证据的 Symbol Graph，进一步建立 Document 和 Directory 依赖索引。
即使只有部分源码，也可以在分析预算内发布有依据的关系。无法确定的目标保留候选或诊断。

同一份图可以支持多种消费方式。影响分析沿反向依赖查找调用者和候选测试，
[社区发现](query.md#从选定关系发现社区)根据选定的关系和权重识别紧密协作的代码，
Coding RAG 可以从相关符号取回定义和调用上下文。传播范围、聚类权重和检索排序由消费者选择，
这些策略不参与判定一次调用能否绑定到某个声明。

### 从用例提炼共享语义

多语言以 Semantic Graph 为共享 IR，共用一条默认的 Semantic Analysis Pipeline。
IR 表达语义概念和事实，Pass 组织分析流程，Analysis 实现推导算法。
每个 Pass 读取已有事实，将推导结果写回 IR，供后续分析直接使用。
Language Adapter 声明参与哪些 Pass，并提供该语言的语法提取和语义规则。

从真实代码中找出无法解释的依赖，沿证据链定位最早缺失的事实。对照不同编译器如何表示同一概念、
如何求解、何时求解，再根据图需要的证据和分析预算选择方案。能跨语言成立的概念与算法沉淀到共享层，
有独立输入和产出的阶段纳入 Pipeline，语言特有的规则由适配器提供。用例同时验证中间事实和最终的图。

例如，TypeScript 的 `let item = await load()` 和 Python 的 `f = run` 都涉及一次写入和随后对变量的读取。
[局部值流](analysis.md#局部值流)复用控制流和到达定义，回答这次读取的值可能来自哪些表达式。
TypeScript 可以借此推导 `item.save()` 的接收者类型，Python 可以借此识别 `f()` 的函数目标。
两者共享值的来源，`await` 的类型规则与名称绑定规则仍由相应语言提供。

同一类语义可以来自语言结构，也可以来自库封装。例如 `for…of` 的循环变量与 `map` 的回调形参都需要元素类型。
适配器从语法和[库模型](analysis.md#库签名实例化)提取各自的约束，交给共享类型分析求解。
库模型只描述能得到证据的输入、回调和输出关系。控制流分析仍以实际源码为依据，库内部的循环不会凭空出现在调用者的 CFG 中。

## 从源码到图

以 `item.save()` 为例。解析器可以识别调用语法。要确定目标声明，还需要知道 `item` 来自哪次赋值、
这次赋值的表达式返回什么类型、该类型有哪些成员。每个答案都可以成为下一步的输入。
最终，调用者可以从图中查到这条依赖及其依据。

```text
同一快照的 Document（源码、清单、配置等）
    ↓ Frontend 提取单文件事实
Facts + 本轮解析上下文
    ↓ Semantic Analysis 按分析级别推导语义
Semantic Graph（共享 IR）
    ↓ Backend 生成图，依次执行 Lowering → Selection → Emission
公共 Node、Relation 和证据
    ↓ 构建 Symbol / Document / Directory 索引，原子发布
只读 Graph
```

| 产物 | 回答的问题 | 生命周期 |
|---|---|---|
| [Facts](../facts.go) | 这一份文件写了什么，名称出现在哪个作用域 | 脱离语法树，可在补料或切换分析目标时复用 |
| [Semantic Graph](../internal/ir/graph.go) | 在这批材料和解析上下文中，每个名称、表达式和调用能绑定到谁 | 一次编译私有，跨 Pass 共享，补料后重建 |
| [Graph](graph.md) | 消费者能查询哪些声明、源码位置、依赖及证据 | 一次成功发布的只读结果，后续构建不改变它 |

**Symbol Graph 是已发布 Graph 中的声明层。** 例如局部绑定可以参与类型推导，最终只需发布调用者到方法的依赖。
源码导航可以另外保留 `CallSite`。能定位到文件的导入还可直接支撑 Document 依赖。
[三层图](graph.md#直接关系如何形成)按发布的证据建立索引，查询无需读取编译器状态。

## 模型与职责

[Extractor](../extractor.go) 逐份处理 Document。[Builder](../builder.go) 持有同一快照接纳的材料。
[一次构建](../compilation.go)根据分析级别制定计划，把 Facts、清单和调用方的解析上下文组织为 `BuildScope`。
[语言规则](../internal/language/scope.go)在此时判断哪些使用可归为[外部依赖](build.md#仓内目标与外部依赖)，结果仅对本轮有效。

| 编译阶段 | 交付的事实 | 实现入口 |
|---|---|---|
| [Frontend](frontend.md) | 语法结构、单文件词法绑定和源码位置 | [frontend/](../internal/frontend) |
| [Semantic Analysis](analysis.md) | 名称、类型、调用候选与每个目标的证据 | [analysis/](../internal/analysis) |
| [Backend](backend.md) | 可发布的节点、关系和诊断 | [backend/](../internal/backend) |

| 共享契约 | 负责的问题 | 实现入口 |
|---|---|---|
| [IR](ir.md) | 如何标识和保存事实，哪些结果可以复用 | [ir/](../internal/ir) |
| [Pass 与 Pipeline](pass.md) | 各步何时执行，需要哪些输入，提供哪些结果 | [pass/](../internal/pass) |
| [语言适配器](languages.md#语言接入) | 哪些语法和分析规则由语言提供 | [language/](../internal/language) |

共享分析直接消费 IR，后端只读取已有语义事实。[目录依赖测试](../internal/layers_test.go)检查这些边界。
[Graph Store](../internal/graphstore)承接发布后的只读查询。

## 追踪一次方法调用

```ts
// model.ts
export class Session { save() {} }
export class Factory {
  static async open(): Promise<Session> { return new Session() }
}

// app.ts
import { Factory } from './model'
class Session {}
export async function run() {
  const item = await Factory.open()
  item.save()
}
```

调用方和声明方都有一个 `Session`。要证明 `save` 指向哪个方法，必须保留每个名称出现的作用域和声明身份。

| 关键 Pass | 写入 Semantic Graph 的事实 | 下一步如何使用 |
|---|---|---|
| exports → link exports → imports | 导出表把公开名 `Factory` 关联到类声明，导入项绑定到该目标 | 在 `app.ts` 查找本地名时能取到跨文件声明 |
| names | `Factory` 在值位置指向 `model.ts` 导出的类，`item` 指向局部声明 | 推导静态接收者和局部变量的类型 |
| signatures | 在 `model.ts` 解析 `open` 的返回值，得到包裹 `model.Session` 的 Promise | 调用点按方法声明读取返回类型，即使本地有同名类 |
| inference | 选中 `Factory.open` 后，表达式分析从 `await` 得到 `item` 的类型，成员分析据此选中 `Session.save` | 同一成员位置的引用与调用共享选择结果 |
| references | 按位置和使用方式确定成员引用目标，保留未解析原因 | 识别调用位置的 callee，区分调用与类型转换 |
| calls | 记录 `open` 和 `save` 两处直接调用及证据 | 后续可以补充分派候选并按使用位置汇集证据 |
| discover uses → roles | 两个使用位置保留调用目标、角色及依据 | 为每个候选生成相应的关系 |
| lower dependencies | `item.save()` 产生 `run → Session.save`。初始化中的调用按声明归属记录 | 发布时可以保留局部声明，也可以把初始化依赖归给 `run` |

对上面的两份文件执行 `Build`，只看 `app.ts` 发出的调用，结果如下。

| 分析级别 | Admission | `calls` 的来源和目标 | 文件依赖 |
|---|---|---|---|
| `O0` | 默认或分析预设 | 无 | 无 |
| `O1` 或 `O2` | `nil` | `run.item → Factory.open`、`run → Session.save` | `app.ts → model.ts` |
| `O1` 或 `O2` | [`AnalysisAdmission()`](admission.md#局部绑定与依赖归属) | `run → Factory.open`、`run → Session.save` | `app.ts → model.ts` |

两次调用都能支撑同一条文件边。只检查文件边无法发现其中一次调用漏绑。

[阶段测试](../internal/pass/pipeline/passes_test.go) 检查以上事实出现的顺序，也覆盖 Go 的 `_, item := Load()`。
返回值按位置保存，忽略第一个结果仍然要从第二个槽位取类型。接收者的类型、选中的成员和调用的可能实现各有自己的证据。

## 分析目标与执行计划

`O0` 建立声明结构。`O1` 优先推导跨文件依赖，保留求出 `item.save()` 所需的局部事实。
`O2` 进一步解析文件内的使用位置。调用方可以分别选择[分析深度](pass.md#分析目标与执行计划)、
[准入策略](admission.md)和[工作预算](build.md#构建预算)。预算耗尽会让本轮构建失败。

## 编译顺序

[默认 Pipeline](pass.md#编译顺序) 让所有参与语言完成当前 Pass，再把结果交给下一步。
例如 `link exports` 汇总导出表后，`imports` 才能确认 `Factory` 的来源。

## 如何扩展语义分析能力

遇到无法解析的用例，从具体使用位置和预期目标出发，对照[各 Pass 的输入与产物](pass.md#各-pass-的输入与产物)，
沿依赖链找到最早缺失或出错的事实，再依次判断。

1. **概念缺失，扩展 [IR](ir.md)**。现有模型能否表达这个事实，区分它的身份和作用范围？
2. **推导能力缺失，扩展 [Analysis](analysis.md)**。已有事实足以支持结论时，是否缺少可复用的推导算法？
3. **分析时序或独立阶段缺失，调整或新增 [Pass](pass.md#增加一个-pass)**。输入能否在消费前就绪？相互依赖的分析可以在同一 Pass 内[联合求解](#固定点求解)。
4. **语言语义有差异，扩展 [Language Adapter](languages.md#语言接入)**。哪些语法或语义规则由具体语言决定？在适配器中提取相应事实、声明参与的 Pass 并提供规则。
5. **已有能力实现不完整，完善具体规则**。模型、算法和时序都已支持时，修正遗漏的分支，并用原始用例验证中间事实和最终依赖。

一个用例可能涉及多层。例如支持 [泛型上界](analysis.md#泛型上界与成员查找)时，IR 用 `TypeBound` 表达上界，
Analysis 用 `ApparentType` 求出查找成员时可用的类型，TypeScript 适配器提取 `extends` 子句。
已有的 `inference` Pass 能按需联合求解这些事实，编译顺序保持不变。

## 固定点求解

有些事实互相依赖。求出 `item` 的类型才能选择 `save`，而成员选择又可能决定下一层表达式的类型。
[联合求解器](analysis.md#固定点求解)在一个 Pass 内跟踪任务读取的事实，候选增加或证据增强时只调度相关任务。
队列清空后，下游读取稳定结果。没有独立证据的环仍可没有目标。

### 数据流求解

`reaching definitions` 和 `flow conditions` 共用前向数据流求解器。前者保留任一路径可能到达的定义，
后者只保留所有可达路径都支持的谓词，供类型收窄与表达式推导消费。它们在不同 Pass 运行，各自收敛后交付结果。
具体的合并规则、回边和取消行为见[基本块上的数据流求解](analysis.md#数据流求解)。

## 依赖发现与细化

[分析阶段](analysis.md#依赖发现与细化)先按使用位置汇集目标，再为每个目标补充角色。
[后端](backend.md#lowering)将这些绑定转换为直接依赖和导航记录。`item.save()` 的调用角色已经明确，
因此直接依赖为 `calls`，无需再为相同目标发布 `uses`。若缺边，依次检查目标、角色和[端点是否入选](backend.md#selection)。

## 验证边界

用[阶段测试](../internal/pass/pipeline/passes_test.go)检查每一步交付的事实，用[语义用例](../tests/semantics)检查最终调用目标与位置。
语言接入还要检查 grammar 兜底、适配器隔离、取消和预算。结构调整时固定输入、分析级别和准入策略，
逐项比较节点、关系、诊断和[三层依赖](corpus.md#跨文件依赖保留率)。同一文件对可能由多个调用支撑，核对文件对后还要回查符号目标。

## 设计依据

- Lattner 和 Adve 的 [LLVM: A Compilation Framework for Lifelong Program Analysis & Transformation](https://llvm.org/pubs/2004-01-30-CGO-LLVM.pdf) §2.1、§3.2 和图 4 说明了显式控制流及公共中间表示如何支撑不同前端复用分析。CodeGraph 保留名称绑定、源码位置和证据精度，语言规则将具体条件翻译成共享的控制流事实。
