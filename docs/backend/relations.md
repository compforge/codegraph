# 关系、证据与源码绑定

读一条边时，先确定两个端点和关系方向，再看发生位置与证据。
例如 `run` 调用了通过别名导入的 `work`，可以从三条路径核对同一次使用。

| 要查的事实 | 读取方式 |
|---|---|
| 哪个声明直接使用了目标 | `run ─calls→ work`，关系位置指向调用表达式 |
| 源码使用的是哪个名字 | 已发布的 `CallSite ─binds_to→ Import`，再沿 `aliases` 查目标 |
| 哪两个文件因此产生依赖 | 从 `depends_on` 的 `SourceRelationIDs` [回查原始关系](query.md#回查聚合证据) |

## Relation 与 Evidence

Relation 表达一次有向代码关系，分类与方向见 [图模型](kinds.md#nodekind-与-relationkind)。
身份由 Source、Target、Kind 与发生位置组成，位置使用路径及字节范围。
相同端点之间的不同关系或不同调用位置保留为独立边，也允许自递归。

Evidence 记录建立关系的依据：Basis 说明推导规则，Confidence 说明证据强度，
可选 Location 指向支撑语法。同一次发生的多条依据合并、去重并确定性排序，避免最后写入覆盖证据。

| Confidence | 证据语义 |
|---|---|
| `exact` | 在给定材料与已支持的静态语义下，绑定或结构关系已确定 |
| `constrained` | 已有词法绑定、导入、接收者或类型等实际约束，但尚不足以确定绑定 |
| `speculative` | 仅有名称匹配、约定、模式或不完整的结构相似性 |

精度顺序为 `speculative < constrained < exact`，不按字符串排序。
目标数量与精度相互独立：只有一个同名目标也不能自动升级；多个合理目标继续保留。
Basis 描述“如何得到这条证据”，Confidence 描述“这条证据能证明到什么程度”；
同一种 Basis 可以因材料和约束不同而得到不同档位，不建立 Basis 到 Confidence 的固定映射表。

**`Relation.Confidence` 由 `Evidence[].Confidence` 推导，不是另一份独立判断。**

- 同一关系的独立证据取最高档，并保留全部 Evidence；重复或更多弱证据不会投票升级。
- 一条证据依赖多个必要推导环节时，取这些环节中的最低档；例如导入、转导出、继承查找不能丢失上游的不确定性。
- Confidence 不参与关系身份，调整分级不会制造另一条同位置关系。
- 同一调用或引用位置出现不同目标的 exact 断言时，保留关系并报告 `conflicting_binding`；较低档的备选目标不构成该冲突。

例如，同一调用关系有 speculative 的名称证据和 constrained 的接收者证据，关系投影为 constrained；
导入为 constrained、转导出为 exact 的必要推导链，最终证据仍为 constrained。
无法提出目标的引用保留使用节点及适用的诊断，不虚构关系端点。
未解析表示当前材料无法建立目标关系，不参与 Confidence 排序。模块语言的
`unresolved_reference` 通过 `Diagnostic.Reason` 区分 `name_not_bound`（名称未绑定）、
`import_target_unknown`（导入目标未知）、`receiver_type_unknown`（接收者类型未知）和
`member_not_bound`（已有接收者类型，成员仍未绑定）。
有[动态访问证据](../static-analysis-limits.md)的成员读写单独记录为 `dynamic_reference`。

confidence 不是概率，exact 也不承诺运行时行为或完整编译器类型检查。
符号间的距离取决于所选关系：词法共同祖先、语义共同所有者和调用路径分别表达不同结构。
通用路径查询提供事实，各消费者选择关系种类及权重。Path 与 Subgraph 保留原始关系及其证据；跨关系的多跳衰减、影响阈值、筛选与排序由消费者决定。

## 使用角色与证据强度

`Uses` 表达目标已绑定、使用角色尚未细化的直接依赖。它可以有 `exact` 证据。
已分类的 `Calls` 同样可能只有 `speculative` 证据。若没有候选目标，图中不会出现指向猜测端点的 `Uses` 边。

一次使用可以有多个目标，每个候选的角色只由自己的证据支持。
同一份证据已经细化为 `Reads` 或 `Calls` 时，投影只产生具体关系。
[通用依赖筛选](query.md#按依赖查询)可同时选中具体关系和仍待细化的 `Uses`，不增加关系或证据计数。

## 源码使用与目标绑定

`payment.charge(order)` 的调用由所属声明到目标的 `Calls` 表达；传递函数值则是 `Reads`。
`UsesType`、`Writes`、`Captures` 和 `UsesResource` 分别表达类型依赖、存储写入、词法捕获和资源关联。
复合赋值同时产生 Reads 与 Writes，已由 Calls 表达的 callee 绑定不再重复发布 Reads。

源码导航按需发布 `CallSite`、`ReadSite`、`WriteSite`、`TypeUse`、`CaptureSite`、
`ResourceUse` 与 `DecoratorUse`。`occurs_in` 指向所属声明或 Document，`binds_to` 指向
当前材料能够证明的直接目标或 Import。`aliases` 保留 Import → Export → 声明的名称链。
导航绑定与声明依赖使用相同证据，但使用不同 RelationKind，不混计 Calls。
名称、接收者线索和位置随发生点提供；receiver 是词法线索。没有目标的可发布发生点仍保留身份。

资源的 `Resource.Expression` 保留路径表达式，`Resource.Path` 保留可证明的快照相对路径。
补料后 ResourceUse 通过 `binds_to` 连接 Document，所属声明通过 `uses_resource` 连接同一目标。
它不证明读取、写入或执行文件。核心不内置平台 API 名称，规则由调用方显式提供。
详见 [资源引用](../resources.md)。

Import / Export 保存每项的名称、位置和 `ModuleBinding`。`specifier` 保存源码中的模块说明符，
`importedName`、`localName`、`exportedName` 分别记录导入名、本地名和公开名。`typeOnly` 记录纯类型限制。
语言适配器从语法确定 `form`，可取 `named`、`default`、`namespace`、`wildcard`、`side_effect` 或 `dynamic`。
侧效应导入和通配转导出没有本地名。`aliases` 连接解析出的目标。

例如 ECMAScript 的 `import Work from "./lib"` 是 `default`，`import {default as Work} from "./lib"` 是 `named`。
Python 的 `from .lib import default as Work` 也是 `named`。查询[模块导出表](../compiler/analysis.md#模块导出表)时，
ECMAScript 的具名字符串 `"*"`、`""` 都按名称查找。显式导出优先于通配转导出，`export *` 不传播 `default`。
Go 未显式命名的 import 只有获得唯一包身份后才补出 localName，不能从路径末段猜包名。

`Document ─imports→ Module / Package` 的 `Relation.Location` 保留导入位置。模块解析能确定来源文件时，
`Evidence.Location` 指向该目标 Document 的范围。每个候选文件保留自身的解析依据与精度。
导入 gitlink 直接以 Document 为目标。文件投影只消费这两类[模块解析证据](graph.md#模块导入和声明使用)。

发布 `DecoratorUse` 时，`decorates` 从该应用位置指向被修饰声明，`binds_to` 从同一位置指向直接引用的本地 Import
或修饰器定义。即使修饰器目标未解析，仍可保留应用关系。修饰应用本身不推导路由或 handler 等业务角色。

显式 extends / implements 子句保留独立 TypeUse，动态基类表达式保留
源码及角色，但不将表达式中被调用的函数误连成基类。

方法级 overrides 和 implements 从派生类或实现类型的方法指向契约方法。关系位置指向源方法名，
Evidence.Location 指向目标方法名。它们属于静态依赖（IsDependency），不产生额外的 TypeUse 或 Calls。
同一对类型的显式关系和方法对应关系各自保留证据与精度。匹配规则见[语言能力](../frontend/README.md)。

使用和模块项不是声明，不进入 declares / encloses / contains 构成的声明结构，因而不污染 outline。
源码存在和目标可绑定相互独立；同一个绑定链中的局部 binds_to 可以是 exact，而跨模块 aliases
仍是 constrained。每条边保留本环节的证据，消费者不能把局部确定性当作整条链的确定性。

图只组织显式接纳的 Document 及其代码事实，不获取外部源码，也不为缺失目标制造占位符号。
没有 binds_to / aliases 可能来自材料缺失、动态行为或分析能力限制，结合诊断与语言能力判断。
身份取决于源码项而非目标。补入依赖后，同一使用或绑定项可获得新目标，旧边及其精度也可能修订；
已返回的 Graph 保持不变。提取器演进可以扩大覆盖，未提取到某种结构不等于源码中不存在它。

## 材料引用

`links_to` 从 symlink Document 指向快照内直接引用的 Document 或 Directory，保留链接链及环。
它不合并节点、不表达源码名称 aliases，也不保证成功解引用；路径及诊断契约见 [Document](../document.md#symlink-材料与关系)。
