# Semantic Analysis · 绑定与推导

> **当前 SDK 编译边界**
> JS、TS 和 TSX 共享 [SDK checker](../frontend/typescript.md#编译器提供的接收者类型)。到达定义保留候选操作数，checker 在各自的源码位置检查成员。
> 声明类型和读取时收窄的类型按不同位置保存，防止某一分支的结论影响其他读取。
> [属性中的函数值](#属性中的函数值)、[跨函数值流](#跨函数值流)和[返回值来源](#返回值来源)记录当前的调用证据。
> 下文有关泛型推导、条件类型、索引、迭代、回调类型、返回类型摘要、判别字段和跨调用成员写入摘要的规则保留为历史设计和回归目标。
> 当前实现通过[跨文件样例](../../tests/semantics/checker_projection_test.go)验证 checker 选中的目标和三层图证据。
> 共享层保留[类型组合](../../internal/compiler/analysis/types/composition.go)、[替换](../../internal/compiler/analysis/types/substitution.go)、
> [实参槽位读取](../../internal/compiler/analysis/types/projection.go)
> 和[接收者收窄](../../internal/compiler/analysis/types/narrowing.go)。
> 当前模块层只对 Python 提供的名称、注解、构造和赋值来源做值推导。Go 使用自己的适配器。
>
> 本文记录共享 IR 的分析规则和回归目标。具体语言能提供的输入见 [语言专题](../frontend/README.md#语言专题)和[实际登记的 Pass](pipeline.md#语言如何选择-pass)。

[编译流程](pipeline.md#编译顺序)规定事实何时可用。本篇解释这些事实如何得出，以及材料不足时能保留哪些结论。
从 [`item.save()`](README.md#追踪一次方法调用) 出发，可以沿一次调用所需的证据逐步查找。

| 问题 | 读取的事实 | 推导规则 |
|---|---|---|
| `item` 对应哪个局部绑定 | `Facts.Lexical` | [作用域与遮蔽](../frontend/README.md#单文件作用域分析) |
| 哪些写入可能到达这里 | `Analysis.Reaching` | [到达定义](#到达定义)与[控制流](#控制流与类型收窄) |
| 此次读取的值来自哪些表达式 | `Graph.ValueSources` | [局部值流](#局部值流) |
| 此处每一条到达路径都能证明什么 | `Conditions` | [路径条件与类型收窄](#控制流与类型收窄) |
| `Factory` 从哪个文件导入，最终指向哪个声明 | `Result.ModuleResolution`、`Analysis.Exports`、`Node.BoundImport()` | [模块导出表](#模块导出表)与[导入绑定](#从导入项到使用位置) |
| `await Factory.open()` 的结果是什么类型 | `Signatures`、`Values` | [表达式与类型](#表达式值类型与绑定) |
| `save` 的定义在哪里 | `Selections`、`Bindings`、`Calls` | [成员选择与调用](#成员选择与调用) |
| 表达式之间的依赖成环时如何收敛 | 各任务读取的事实及变化 | [固定点求解](#固定点求解) |

[共享索引](../ir/README.md#共享索引)给出各类事实的身份与生命周期。分析规则只读取本轮材料与已有证据。
[依赖发现与细化](#依赖发现与细化)按使用位置汇集候选，分别判断每个目标的使用角色。

## 控制流与绑定

词法作用域确定名称归属。控制流分析进一步区分同一名称在不同路径上的取值。
到达定义和路径条件共用[前向数据流算法](#数据流求解)。到达定义为模块导出和名称绑定提供输入。
Python 的 `guard operands` 将测试中的名称绑定到运行时类。后续比较使用类的身份，允许不同导入别名指向同一个声明。

### 结构化控制流

[Python 和 ECMAScript 适配器](../frontend/README.md#语言接入)按求值顺序记录[结构化控制流](../../internal/ir/structured_flow.go)。
`reaching definitions` Pass 逐文档通过[共享 Lowering](../../internal/compiler/analysis/flow/lower.go)生成本轮[控制流图](../../internal/ir/flow.go)（CFG）。
每个函数体都有独立入口。`FlowVariable` 同时记录名称和所属作用域，区分同一函数内的块级绑定。

| 结构 | 如何连接基本块 |
|---|---|
| 分支 | `Split` 把谓词和真假方向附到两条边上。短路时只在需要的路径计算右侧。`Join` 只合并仍可继续的路径。 |
| 循环 | 正常完成循环体和 `continue` 都经过更新步骤。回边连接到下一次测试或后测循环的入口。正常耗尽时可以执行 `else`，`break` 绕过它。 |
| `switch` | 先求选择表达式，再沿未命中路径按源码顺序求各个标签。全部未命中才进入 `default`。分支贯穿直接进入下一段语句，跳过标签求值。 |
| 异常处理 | [异常边](#异常控制流)连接受保护代码和处理分支。离开区域前执行清理，保留各条路径原定的去向。 |
| 跳转 | 循环接管 `break` 和 `continue`。`return` 记录可达返回值，抛出异常的路径没有正常结果。 |

JS / TS / TSX 的 [SDK checker](../frontend/typescript.md#编译器提供的接收者类型) 在 `switch` 各分支中选择声明。
共享 CFG 跟踪各路径实际执行的写入。重复的无副作用字面量标签只能从上一段贯穿进入。
`break` 跳到当前 `switch` 出口，`continue` 仍跳到外层循环的更新步骤。
[到达定义测试](../../internal/compiler/analysis/flow/switch_test.go)同时核对居中的 `default`、计算标签和 `finally` 清理路径。

建图和传播共用 `FlowSteps` 预算。条件求值的默认表达式若只读取名称，读取时的输入和两条路径的出口状态相同，
可以直接在当前块记录读取。若包含写入则保留分支。汇合时，来自同一份不可变定义列表的路径可以复用该列表，
仍需合并各路径的 `MayBeUnbound` 标记。
按需裁剪只作用于本次编译的 CFG。
[共享测试](../../internal/compiler/analysis/flow/lower_test.go)覆盖分支展开、取消与预算耗尽。

### 异常控制流

假设函数先把变量 `f` 绑定到主实现，再在 `try` 中切换到备用实现。若切换前后都可能抛出异常，
处理分支中的 `f()` 就有两个候选。[共享建图算法](../../internal/compiler/analysis/flow/exception.go)在进入保护区域和每次写入、
删除或失效后保留可能的异常路径。显式抛出直接进入异常路径。这样可以覆盖两次写入之间的失败，无需为每次读取增加异常边。

只有保护体抛出的异常才进入本组处理分支，正常完成保护体时才进入 `else`。
普通处理分支按源码顺序选择首个匹配项。未匹配的异常、处理分支或 `else` 抛出的异常都向外传播。
在 `except E as err` 中，筛选表达式先求值，匹配后写入别名，再通过 `FlowAssume` 记录实例条件。
[绑定与收窄](../../tests/semantics/python_narrowing_test.go)仍需证明 `E` 唯一指向一个类。

处理异常组时，一个分支可以只处理一部分异常。建图时分开跟踪尚未命中、已经命中和处理时又抛出异常的路径。
第三类路径的写入仍能到达后面的处理分支，但最终必须向外传播异常。只有已经命中且没有待传播异常的路径可以正常离开。
由于不推断运行时子组的完整组成，命中后仍保留剩余异常向外传播的可能。

`finally` 中的读取汇合所有入口的事实。清理正常完成时，分别恢复原定的正常执行、返回、抛出、跳出或继续循环。
例如返回路径上的写入可以影响清理时的读取，不能影响 `try` 之后的普通语句。
若清理自身跳转，新跳转取代原去向。函数摘要只保留最终能离开函数的返回值，表达式仍在原返回位置求值。
JS / TS / TSX 在函数或模块顶层的 `try` 中区分两种对象展开读取。
例如 `finally { copy = {...slot} }` 内的读取仍需考虑异常路径。
同一块中在 `try` 之后直接调用 `copy.cb()`，若能证明只有这一次赋值到达，就只消费正常离开的写入。
[适配器](../../internal/frontend/ecmascript/spread_flow.go)为此追加带 `NormalOnly` 的属性快照。
两种快照都按完整的 `FlowAccess` 保留证据，缺少正常快照时不能假设展开得到空对象。
[跨语言用例](../../tests/semantics/tsflow_test.go)覆盖清理中的调用、后续调用、外层捕获与循环跳转。

嵌套清理中，相同的异常或跳转目标可以共用清理入口。展开和传播均计入 `FlowSteps`。
见[到达定义与嵌套清理测试](../../internal/compiler/analysis/flow/exception_test.go)及[跨文件函数值测试](../../tests/semantics/callable_values_test.go)。

### 到达定义

[Reaching Definitions](../../internal/compiler/analysis/flow/reaching.go) 在 CFG 上向前传播每个名称可能来自的写入位置。写入产生一个新定义并替换旧定义，
删除使名称失去当前值。汇合处取可达前驱的并集，`return` 和 `raise` 结束的路径不参与后续汇合。

```python
def choose(flag):
    from first import run as f
    if flag:
        from second import run as f
        f()                     # second.run
    f()                         # first.run 或 second.run
```

`Analysis.Reaching[path].Uses` 按读取位置记录定义集合，`Exit` 按名称记录模块正常结束时的定义集合。
上例第一次调用只读到第二个导入项，第二次调用可以读到两个。若去掉第一次导入，`flag` 为假时 `f` 尚未赋值。
汇合结果用 `MayBeUnbound` 保留这一信息，名称解析不会据此认定 `second.run` 是确定目标。

同一个展开位置可以同时读取对象及其多个属性。[属性快照](../../internal/ir/reaching.go)用 `Snapshots` 分别保存每个槽位当时的定义。
对象的普通读取仍按原位置查询。经过 `finally` 时，同一槽位各路径的定义汇合，其他槽位和对象本身的定义分别保留。
每个保留的定义占用一份 `Evidence`。

跨块传播只需保留在某个基本块首次写入前就可能被读取或捕获的局部变量（upward-exposed uses）。
模块绑定还要供出口查询。收敛后按块重放全部访问，为只在块内使用的值也生成逐位置的定义集合。

`reaching definitions` 只需要文件内的位置和路径，因此可以先于 `exports` 运行。
`exports` 用模块出口选择可转发的名称，`names` 将每次读取关联到已链接的导入项或局部声明。
对于 Python 的 `saved = f`，`calls` 读取赋值当时的 `f`，后面对 `f` 的重新赋值不会改变 `saved` 已经取得的函数。
见[阶段测试](../../internal/compiler/pipeline/reaching_test.go)和[调用与导出用例](../../tests/semantics/python_reaching_test.go)。

### 局部值流

控制流决定哪些路径能走到读取处，到达定义给出这些路径上最后的写入。Value Flow 将每次写入关联到
当时求值的表达式，Type System 再判断这些值有哪些类型、支持哪些成员。

```ts
let item
try {
    item = await load()
} catch {
    return
}
const saved = item
item = fallback()
saved.save()
```

`catch` 没有通往 `saved` 的正常出口，因此复制处只有一个来源 `await load()`。
末尾的调用仍通过这个来源查找 `save`。若去掉 `return`，异常路径可能没有给 `item` 赋值，调用目标就缺少证据。

适配器把写入和右值的源码位置记入 `ValueFlow.WriteSources`。到达定义完成后，
`Graph.ValueSources` 按读取位置查询这些事实，保留右值原来的求值位置。
Python 的 `calls` 据此追踪函数候选，`inference` 在固定点求解中依赖每个右值的类型。
不同路径的类型可以合为联合类型。若存在未赋值路径、未知写入或尚无类型的来源，就不能只用已知分支发布结论。

局部存储通常只在同一函数体内追踪。[闭包捕获](#闭包捕获)可以把稳定的来源传给延迟执行的读取。
复制值保留复制时的来源，对象属性之后的变化由[成员值流](#成员值流)单独追踪。
值流是编译期证据，Backend 可以只发布调用者到目标方法的依赖。
见[局部值流用例](../../tests/semantics/typescript_value_flow_test.go)。

### 成员值流

`box.row` 有两个独立的问题。属性键在哪里声明，决定了图中读写依赖的目标。
属性此刻存放什么值，决定了 `box.row.save()` 应该查找哪个方法。

```ts
const box = { row: first() }
if (flag) box.row = second()
const copy = { ...box }
box.row = third()
copy.row.save()
box.row.save()
```

展开在读取 `box` 时取得属性值。`copy.row` 的候选来自 `first()` 和 `second()`，
随后对 `box.row` 的写入只让最后一行读取 `third()`。两次调用都能沿原始表达式追踪跨文件目标。

当前 TypeScript 适配器通过 [checker](../frontend/typescript.md#编译器提供的接收者类型) 查询每个使用位置的声明。
上例中，`copy` 的创建位置和 `box` 的后续写入不同。共享 IR 保留声明与使用的源码范围，
不维护对象内存模型，也不把一条 `writes` 边解释为后续所有调用的目标。
经由别名或被调用函数改写属性后恢复调用目标，仍是[跨文件回归目标](../../tests/semantics/callable_values_test.go)。

`WriteSources` 可以标明适配器已经证明的初始化值或局部赋值来源。
例如 [Go 的直接字段分派](../../internal/compiler/analysis/checkedcall/callbacks.go)还要求已知字段归属、有效的初始化位置和安全的接收者。
缺少目标文档或无法证明来源时，保留当前快照能确定的声明和使用。

### 闭包捕获

词法绑定回答闭包读的是哪份存储。要用这份存储推导调用目标，还要知道闭包执行时可能读到哪些值。

```ts
function schedule(flag: boolean) {
  let item = create()
  if (flag) item = restore()
  return () => item.save()
}
```

[词法捕获](../../internal/compiler/analysis/dependency/refinement.go)表达内部函数引用了外层声明。
它无法单独证明闭包执行时 `item` 的值。各函数体在控制流中有独立入口，
[到达定义](../../internal/compiler/analysis/flow/reaching.go)只沿同一函数体内的可达路径传播。
TypeScript 的 `save` 目标由 checker 查询。共享层不把闭包创建点当作调用点，
也不把外层的路径条件直接复制给另一个函数体。

ECMAScript Frontend 标出闭包创建时对捕获变量的读取。[Compiler](../../internal/compiler/analysis/flow/captures.go) 在每个函数体内判断哪些读取仍然稳定。
先按块内执行顺序反向扫描，剔除后面还有同一存储写入或删除的捕获读取。屏障使所在块的所有捕获读取失效。

- 没有后继时，块内检查就能得出结论。还需跨块判断的单次读取沿[后继](../../internal/compiler/analysis/flow/writes.go)查找，遇到写入就停止。
- 同一 `FlowVariable` 有多处读取需要跨块判断时，从写入、删除和屏障所在的块沿入边反向传播。只要后继能到达这些块，当前块剩余的捕获读取也失效。
  例如赋值在创建闭包之前，通常不影响这次捕获。若循环回边能再次执行这条赋值，就不能证明该值稳定。
- 分组使用变量名、词法作用域和接收者位置。每个函数体按需建立一次入边索引，各组复用遍历空间，处理结束后释放。

[对照案例](../../tests/cases/testdata/typescript/calls/captured-binding/)中，只有所有后续路径都能排除改写时，Compiler 才保留这次读取供到达定义分析使用。

见[独立入口测试](../../internal/compiler/analysis/flow/reaching_test.go)和[跨文件调用用例](../../tests/semantics/typescript_value_flow_test.go)。

### 控制流与类型收窄

```python
from events import Message

def encode(x):
    if not isinstance(x, Message):
        return None
    return x.to_json()
```

[Python 适配器](../../internal/frontend/python/narrowing.go)将 `isinstance` 记录为带方向的类测试。
上例中否定分支提前返回，只有通过测试的路径能到达 `x.to_json()`。
`guard operands` 需要把 `Message` 绑定到唯一的类对象。Partial Compilation 缺少类声明时，保留已有的名称和控制流信息。

#### 运行时类型检查

[条件传播](../../internal/compiler/analysis/flow/conditions.go)按词法绑定记录已证明的测试。写入和删除使对应绑定的证明失效。
多条路径汇合时，只保留每条路径都能证明的同一类、同一方向的测试，并取较弱的置信度。
同名但来自不同模块的类各有独立身份。重复测试同一个类只需保存一次。
[接收者收窄](../../internal/compiler/analysis/types/narrowing.go)只从肯定测试提取实例，内建类测试不能覆盖已有的值来源。
见 [Python 跨文件调用和异常别名](../../tests/semantics/python_narrowing_test.go)。

TS / TSX 的判别字段、枚举、数组测试和用户谓词由 checker 在使用点求值。
[阶段测试](../../internal/compiler/pipeline/narrowing_test.go)检查选中的声明及其所属文件。

#### 空值收窄

TS / TSX 的空值检查也由 checker 处理。共享层消费使用点的选择结果。
[控制流用例](../../tests/semantics/typescript_flow_test.go)记录相关回归目标。

## 模块导出表

```ts
// impl.tsx
export function fetchItem() { return 1 }

// bridge.ts
export { fetchItem as load } from './impl'

// app.js
import { load } from './bridge'
export function run() { return load() }
```

`module targets` 先找到 `bridge.ts` 和 `impl.tsx`。[ECMAScript](../../internal/frontend/ecmascript/exports.go)
在 `exports` 登记公开名 `load` 的源码位置，以及它从 `impl.tsx` 转发 `fetchItem` 的规则。
[Python](../../internal/frontend/python/exports.go) 按正常出口的定义筛选模块直接成员和模块级导入绑定。
两种适配器都用 `ImportSite` 指定转导出的来源项，声明归属始终留在定义处。
ECMAScript 在 [Export 节点](../ir/README.md#导出完整性)上记录本地导出的直接目标。
登记导出规则和生成 `aliases` 边时共用这份绑定。函数表达式的私有名称不会参与模块级同名导出，直接导出的匿名函数按名称标记的源码区间匹配。
在[重载函数经本地改名导出](../../tests/cases/testdata/typescript/imports/local-export/)的例子中，`read` 只指向 `parse` 的实现，两个签名仍各有自己的符号。
下游的 `load` 指向本地导入项，调用方通过 `Analysis.Exports` 查到最终实现。

适配器按语法区分具名项与通配项。[导出键](../../internal/ir/exports.go)用 `Wildcard` 标记通配规则，`Name` 可以是空字符串。
例如 `export { "*" as Work } from "./lib"` 只转发名称为 `"*"` 的目标。即使 `lib` 还导出了 `Extra`，这条语句也不会公开它。
`export { "" as Work }` 同样只选一个名称。换成 `export * from "./lib"` 时，才按星号规则传播符合条件的名称。
[跨文件测试](../../tests/semantics/module_string_names_test.go)覆盖直接导入、转导出和补料后的目标。

每个适配器在定义处标记声明可以出现在哪些位置。例如 TypeScript 的 interface 只用于类型位置，
class 同时提供类型和值。Python 的模块变量既能被读取，也能出现在注解里。
转导出保留定义语言给出的分类，`export type` 进一步限制该路径上可用于求值的目标。

[link exports](../../internal/compiler/analysis/binding/exports.go) 对每个公开名称保留几种查询结果。以 `bridge.ts` 的 `load` 为例，
导航沿 `aliases` 到达 `bridge.ts` 中的 Export，调用则直接使用 `impl.tsx` 中的函数声明。

| 查询 | 消费者与语义 |
|---|---|
| Items | 导航需要的公开源码项。具名转导出保留自己的位置，星号转导出沿用来源项 |
| Declarations | 具名导入可关联的最终目标 |
| Boundary | 转导出路径到达的外部、未加载或无法枚举的边界，用于诊断归因 |
| External | 外部声明的原始模块名、导出名和路径上的纯类型限制，供语言扩展查询声明环境 |
| Types | 类型注解、基类和接口使用的类型候选 |
| QueriedValues | `typeof load` 查询值的类型，可经过纯类型导入 |
| Values | 值位置的候选，必须存在一条允许传值的路径 |

工作队列从已知目标出发，沿转导出规则向使用方传播。相同目标只有在首次发现或证据变强时才入队。
显式名称优先于星号，未绑定的显式导出也会遮蔽同名星号目标。没有声明来源的循环保留源码项和缺口。
多条路径指向同一目标时保留最强证明，各查询在自己的候选集合内判断歧义。
具名转导出的外部来源沿相同规则传播。改名只改变公开名称，原始模块名和导出名保持不变。
同一来源经多条路径到达时，至少一条路径允许传值才能用于运行时调用。不同来源或不同边界不能证明唯一的外部声明。
[声明环境](../frontend/typescript.md#声明环境) 可以据此提供类型信息，无需为外部目标创建仓内声明或依赖。
无法枚举名称的星号导出只标记模块的导出集合不完整，不能证明某个具体名称来自外部。
规则和新增证明受 Evidence 预算约束，取消或超限时不安装部分导出表。
分批分析时按文档[复用导出绑定](../resource.md#跨批次复用导出绑定)，规则变化沿转导出传播，循环中的旧证明也可能失效。
[编译阶段测试](../../internal/compiler/pipeline/passes_test.go)检查导入绑定开始前的表内容，
[链接测试](../../internal/compiler/analysis/binding/exports_test.go)覆盖循环、重复路径、证据增强和失败边界。

## 从导入项到使用位置

单文件作用域分析用 `ImportSite` 记录导入语句和语句内的项序号。即使两个局部名称相同，
或者多个名称共享一段语句范围，每个绑定仍能指回自己的源码项。单文件 Facts 不保存跨文件目标。

当模块匹配唯一时，具名导入和默认导入可以[共享导出目标](../resource.md#跨批次复用导入绑定)。
同名导入可以指向同一组声明，导入位置、别名、类型限制和失败原因仍各自独立。

[内联导入](../frontend/javascript.md#模块绑定)直接将使用位置关联到 `ImportSite`，可以跳过局部名称查找。
[名称绑定](../../internal/compiler/analysis/module/names.go)根据导入项的 `TypeOnly` 区分类型与运行时读取。
运行时读取只选择导出表中的值。直接调用已绑定的导出函数时，`calls` 记录 `imported_binding` 证据，
函数名与被调用目标相同的情况下不再重复生成 `reads` 边。

以 `run()` 为例，候选筛选把本次词法查找的结果 `LexicalMatch` 交给名称绑定。控制流选出当前可见的定义后，
如果同一位置只有一个可见绑定，且表达式读取的正是这个值，引用、操作数和直接调用就可以共享只读的目标列表。
词法匹配用完即弃。引用保留导航目标，操作数单独记录可供求值的定义位置，两份证据各自计入预算。
例如，同一执行作用域内在 `const run = …` 之前读取 `run`，可以导航到这条声明，却不能使用它的初始值。
类型查询、带限定符的成员和控制流守卫分别按自己的名称空间和读取位置求解。

Python 按源码顺序处理同一条导入语句中的各项。以 `from lib import run as x, other as x` 为例，
符号表保留两个绑定。控制流记录两次写入，第二次覆盖第一次。
[exports](../../internal/frontend/python/exports.go) 读取模块出口的定义，
因此本地调用与下游模块经 `x` 访问的都是 `other`。即使暂时找不到 `other`，也不会回退到 `run`。
完整图仍保留两个 Import 节点与各自的来源，见[导入绑定测试](../../tests/semantics/python_import_bindings_test.go)。

同名导入分散在多条语句时，需要区分使用位置和模块出口。

```python
from first import run as x
x()                         # first.run
from second import run as x
x()                         # second.run
```

`Graph.VisibleBindings` 用[到达定义](#到达定义)从词法候选中选择生效的导入项。下游的 `from bridge import x` 读取模块出口，
因此只转发第二项。若两次导入之间定义了一个函数，函数体可能稍后才执行，不能仅凭定义位置推断它读取第一项。
Python 适配器保留 `with` 语句体和 `match` 分支内部的求值顺序。
离开这些区域时，`InvalidateWrites` 用 `UnknownWrites` 记录其中可能改写的名称。
Flow Conditions 在此清空路径条件。到达定义只对可能改写的名称放弃原有结论，因此无关的循环不会让已被覆盖的导入重新生效。

[imports](../../internal/compiler/analysis/module/bindings.go) 把临时绑定挂在本轮的 Import 或转导出节点上，后续 Pass 通过 `Node.BoundImport()` 读取。
在[模块导出表](#模块导出表)的例子中，`app.js` 的导入项同时保留供导航使用的 `bridge.ts` 转导出项和可调用的 `impl.tsx` 声明。
命名空间导入保留目标模块，在看到具体成员名时查询其导出表。纯类型导入不提供运行时的值。

引用、继承和调用先在使用位置查找可见绑定，再按该项读取所需的目标。假如 Python 文件顶层写了
`from first import run`，函数内又写了 `from second import run`，该函数内的 `run()`
只使用后一个导入项。局部参数遮蔽导入时也不会回退到外层同名声明。
[作用域回归用例](../../tests/semantics/import_identity_test.go)检查这些跨文件目标。

Symbol 层直接表达 `run ─calls→ fetchItem`。导入和转导出链解释目标的来源，
调用者查询无需经过这些源码项。发布范围见[实体选择](../admission.md#发布实体选择)。

## 直接类型别名

`type Record = Item` 和 `type Item = Entry` 分别引入一个可以导航的声明。Frontend 在右侧完整表示一个类型名称时，
给名称末端的引用标记 `Reference.AliasTarget`。括号和路径限定符不改变这个判断，类型实参、指针、数组和联合等构造则需要独立求值。

[名称绑定](../../internal/ir/type_aliases.go)沿用当前的作用域和导入结果。只有唯一目标是仓内类型声明时，
才从别名声明写出一条 `aliases` 边，记录右侧名称位置、绑定置信度和 `type_alias` 依据。
例如 `Record ─aliases→ Item ─aliases→ Entry` 保留中间的 `Item`。类型位置仍生成 `uses_type`，
文档和目录的依赖汇总只采纳后者。指向外部库、缺少声明或存在多个候选时，保留已有的引用证据。

[成员查询](../../internal/ir/hierarchy.go)先在当前符号的声明中沿 `contains` 查找符合条件的成员。
找不到时，用 `Result.DirectTypeAlias` 读取当前图中的一跳绑定，沿途保留最弱的置信度。
`Record → Item → Entry` 中，`Entry.id` 对 `Record` 仍是直接成员。只有经过 `extends` 才算继承。
如果直接路径与继承路径指向同一声明，合并候选时保留直接可达性和最强的路径证据。
别名可以在层级索引建好之后才完成绑定，查询沿[节点上的直接绑定](../ir/README.md#直接类型别名完整性)读取本轮的边，无需重建层级或复制成员。

[`Result.ResolveTypeAlias`](../../internal/ir/type_aliases.go) 沿直接边查询终点。只有到达一个非别名的类型声明时才返回该声明。
如果中间缺少直接边、出现冲突或形成循环，查询无法证明终点。已绑定的直接边仍可用于导航。
例如 `type Left = Right` 与 `type Right = Left` 互相引用时，能定位两处声明，不能据此选定一个最终类型。
[检查点恢复](../../internal/compiler/pipeline/type_aliases_test.go)从已记录的边重建查找表，无需 SDK 参与或再次计入关系预算。

## 表达式、值、类型与绑定

名称绑定、成员选择、签名和表达式值分别索引，字段与身份见 [IR](../ir/README.md#表达式值类型与绑定)。

提取阶段的 [ValueFlow](../../internal/ir/expressions.go) 保存单文件的操作数、写入来源和字面量位置。
类型修饰由 `Type` 保存。TypeScript 直接把 checker 给出的声明映射为 `Selection`。
求值规则沿词法绑定、导入和类型层次推导候选。值之间的依赖只表达类型计算读过哪些输入，
不能证明运行时对象流向，也不会自动生成公共依赖边。

[Inference](../../internal/compiler/analysis/inference/inference.go) 按需求解声明签名所需的类型别名、候选接收者和调用注解可达的表达式。
当输入增加候选或证据变强时，工作队列重新计算读取该事实的表达式，直到收敛。
无独立依据的环得到空候选集。`Lookup` 区分已求值但无证据和从未求值。
每次求解在收敛后才写入结果，预算失败或取消会终止本轮编译。
`Analysis.TypeSteps` 为表达式和成员分析的每次任务执行及每个产出候选计费。
[模块名称绑定](../../internal/compiler/analysis/module/names.go)为表达式求解名称操作数时，按实际查询的源码位置计费。构造表达式和被调用名称共用同一个位置时只计一次。
`Analysis.FlowSteps` 单独限制 CFG 上的传播工作。`analysis.GraphReport.Analysis` 分别记录实际消耗。

### 部分类型信息

类型事实可以分步补全。以一个从外部接收数据的函数为例，`isRow` 在另一个文件中声明了类型谓词 `value is Row`。

```ts
function saveFirst(input: unknown) {
  if (!Array.isArray(input)) return
  input.find(isRow)?.save()
}
```

1. `input` 的声明给出顶类型 `unknown`。它能作为类型实参参与替换，单独使用时无法确定成员来自哪个声明。
2. [路径条件](#控制流与类型收窄)证明到达 `find` 的路径都通过了数组检查。求解器只在这个读取位置补上 `ArrayLayer`。
   如果输入本来就是 `Row[]`，检查会保留已有的元素类型。
3. [库签名](#库签名实例化)从数组形状识别 `find`，再从 `isRow` 的谓词取得元素类型 `Row`。
   `save` 由此获得仓内目标。把 `isRow` 换成普通布尔函数时，结果仍为 `unknown`，无法据此确定 `save` 的声明。

求解器区分**显式顶类型**与**缺少类型证据**。`unknown[]` 可以提供迭代、索引和回调上下文。
`unknown | T` 归约为 `unknown`，`unknown & T` 归约为 `T`。这些规则只对顶类型本身生效。
缺失的声明、尚未求出的操作数和不支持的语法都不会自动变成顶类型，否则求解器可能在其他输入到达前就发布错误的候选。
见[分阶段用例](../../internal/compiler/pipeline/narrowing_test.go)与类型归约用例。

### 复合类型与候选集合

`TypeSet` 记录一次求值发现的候选。`Type` 表示其中一个类型，可以带有联合或交叉结构。
例如 `A | B` 是一个接收者。将它拆成两个独立候选会丢失“所有分支都必须支持本次操作”这一前提，
也会让某一分支先收敛时产生的成员边难以撤回。

1. 类型模型用以下结构保存组合类型
   `Composition[Type]`，每个组成类型独立保留声明、泛型应用位置和成员过滤条件。
2. 成员查找按原结构保存各分支的 `Selection`，分支访问和候选均计入 `TypeSteps`。
   求解器只调度有依赖的事实，整个接收者及其成员选择一起提交。
3. 语言规则按操作组合查找结果。继续求值需要每条路径的类型信息，投影到 Symbol Graph 时按目标声明去重。
   复合类型自身不增加公共节点。详见 [TypeScript 成员规则](../frontend/typescript.md#联合与交叉类型)。

[Go](../../internal/frontend/golang/expressions.go) 对调用结果、成员、下标和 range 等需要传播的接收者求值。
[模块层](../../internal/compiler/analysis/module/expressions.go)读取 Python 参数注解和运行时类型测试的类操作数。
JS / TS / TSX 的默认适配器将[联合属性](../frontend/typescript.md#联合与交叉类型)和[可选成员](../frontend/typescript.md#被调用成员的声明)的声明证据写入 `PropertyReferences`，仅供[引用绑定](../../internal/compiler/analysis/module/references.go)读取。
若到达定义提供多个接收者，适配器逐个核对成员，全部通过后才合并为 `Selection`。
没有值线索的文档跳过求值。每种语言决定哪些证据允许传播，例如未能收窄的联合类型可以保留未知。

### 对象字面量

```ts
function make(row: Row) {
  return { item: row, ...extra, nested: { row } }
}
make(row).nested.row.save()
```

对象的结构类型由定义位置和泛型环境确定。求解器可以先得到整个对象的类型，
等到读取 `nested` 时再定位它的值。这里 `nested` 写在 `extra` 后面，查找时无需读取 `extra`。
继续读取 `row` 会回到 `make` 里的形参，最终由 `Row` 提供 `save` 的声明。

跨文件调用返回的对象可能因早先的未知展开而整体成为 `any`。例如 `return {...unknown, item: first, ...(flag ? {item: second} : {})}`。
对于直接导入的同步函数，[值流](../../internal/frontend/ecmascript/spread_flow.go)从唯一返回对象中按覆盖顺序查出仍可到达 `item` 的各次写入。
[默认 checker 查询](../../internal/frontend/ecmascript/tsprogram/returned_field.go)逐一核实调用签名、局部常量的构造来源及成员声明。
仅在每条路径都能证明同一个类和成员时，读取结果才以各写入值为输入，并分别保留键的位置。
覆盖前的值和无关字段不参与类型查询。若后续展开可能改写该键且来源不明，这条路径不提供成员证据。

#### 缺失属性与类型拓宽

```ts
const result = flag ? { item: row } : {}
const saved = result.item
saved?.save()
```

假设 `row` 来自另一份文件中的 `Row`。两个对象字面量在同一个表达式中参与推导，
第二个对象确定缺少 `item`。TypeScript checker 将缺失分支计入值的类型 `Row | undefined`。
若读取、常量别名和初始化器的类型一致，[表达式投影](../../internal/frontend/ecmascript/tsprogram/expression.go)保留两条分支。
可选链的成功路径单独取 `Row`，原始读取和声明仍保留 `undefined`。

- 条件表达式、数组元素和未注解的返回值可以形成共同的推导上下文。嵌套对象按同名属性继续配对。
  已经绑定的值在控制流汇合时保留各自的类型。显式联合类型仍要求每个分支都支持该操作。
- 一侧是有完整属性表的声明类型时，另一侧直接写出的对象可以省略可选键。
  兼容性检查要求覆盖必选键，逐一验证给定字段。
  标量按值类型检查。对空数组，声明中的数组层已经足够，类型别名也可在求值后提供这一层。
  某个字段尚未求出时，查找等待对应事实更新。未知来源、计算键和不确定的展开不能证明缺失。
- 例如 `const page = ok ? read() : {entries: []}`，当返回类型有 `entries: Entry[]` 和 `row?: Row` 时，
  即使 `Entry` 来自未提供的依赖，也能沿 `page.row?.save()` 找到仓内的 `Row.save`。
  这个证明只用于判断当前分支是否能省略 `row`，不提供 `entries[0]` 的元素类型。
  对 `{row: Row} | {row?: undefined}`，第二支提供了明确的缺失值，读取后仍要根据使用位置排除空值。
  见[跨文件可选成员用例](../../tests/semantics/typescript_objects_test.go)。
- `saved` 的类型保留缺失分支。`?.` 只在当前接收者上排除空值，因此 `result.item?.save()` 可以指向
  `Row.save`，而 `result?.item.save()` 缺少同样的证据。普通写入和方法分派仍需检查所有分支。

TS / TSX 在条件表达式和 `??` 汇合时，由 checker 归约类型。普通属性读取按使用点保留的声明取证。
例如 `ready` 的类型为 `Item`，而 `{raw: x, size: 0}` 满足 `Item` 的必选属性时，
`(flag ? {raw: x, size: 0} : ready).size` 可以只指向 `Item.size`。
在 `value ?? {size: 0, rank: 'x'}` 中，若两侧的 `rank` 分别为 `number` 和 `string`，checker 保留两种对象类型，`size` 可有两份[属性来源](../frontend/typescript.md#联合与交叉类型)。
相邻字段类型未知时，仍按 checker 选中的 `size` 声明记录读取。该证据不能证明相邻字段的类型或方法调用目标。
见[属性位置用例](../../tests/semantics/typescript_objects_test.go)。

#### 展开顺序

在 `make` 的例子中，如果改为访问 `item`，求解器要先检查 `extra` 是否覆盖这个键。

1. 从最后一次展开向前查找，遇到该键最后一次直接写入就停止。每次检查展开都消耗 `TypeSteps`。
2. 展开源提供该键时，保留源对象的类型和替换环境。只有确认缺少这个键才继续往前找。
   同一次查找可复用相同实例的缺失结论。遇到循环、未知键或可能覆盖的可选成员时保留未知。
   联合类型的各个分支都提供指定键时保留各自的声明和类型环境。全部缺失时继续查找，只有部分分支提供时保留未知。
3. 展开源类型尚未就绪时，成员查找订阅它的变化。求解器等输入更新后重试，收敛前不发布临时目标。
4. 普通属性值和类型位置的索引访问共享查找规则。键的位置决定引用目标，值的位置用于推导后续成员的类型。

在上例中，`nested` 和 `row` 的读取分别指向对应的属性键，`save()` 仍指向 `Row` 的方法。
成员绑定先检查操作是否适用于每个联合分支，再为实际选中的键复用已有声明或按源码位置建立 `Property`。
同一键经过多次展开或泛型实例化仍是一个目标。不同分支的同名键保留各自的候选位置。
例如一条路径读取接口的继承属性，另一条路径读取重新构造的对象，
[两处源码证据](../../tests/semantics/typescript_objects_test.go)分别指向接口属性和字面量键。
键有源码贡献和词法父节点，不会因此成为外围函数或模块的成员。
例如 `{ item: row }` 中，属性声明和声明边覆盖 `item: row`，导航位置只覆盖 `item`。
简写 `{ row }` 的两个范围重合。

[跨文件用例](../../tests/semantics/typescript_objects_test.go)覆盖返回值、展开顺序、嵌套泛型和调用证据。

### 索引签名

分析 `table[key].save()` 时，先根据 `key` 的类型选择适用的索引签名，再用签名中的值类型确定 `save` 的接收者。
例如 `type Table<T> = Record<string, T>` 在定义处保留值类型 `T`，只有读取 `Table<Row>` 时才代入 `Row`。

- [成员查找](../../internal/compiler/analysis/module/members.go)优先使用具名成员。确定没有对应声明时，才按名字查索引签名。
- 选择索引签名要求唯一匹配。有限键集合允许读取其中的静态名字，动态键需要开放的键域。
  若下标是字面量联合，逐个查询后合并值类型。任何一个键没有结果，整个读取保持未知。
  直接写出的键集合在提取时记录。别名或泛型形参提供的键域在读取或枚举时按当前实例求值。
  枚举整个集合可以读取统一的值类型，多个候选或证据不完整时保持未知。
- 旧版求值规则回到签名定义处，应用接收者携带的替换环境。下标、类型位置的索引访问和泛型实参推导共享这条路径。
  键匹配与值读取消耗 `TypeSteps`。索引签名可以传递类型，不能凭空增加一个字段声明。
- 唯一匹配索引签名的属性读取按语言内建索引操作计入 `builtin`。它解释如何取得值，
  不证明运行时一定存在该键，也不为写入、调用或值上的后续操作提供目标。联合类型的每个分支都要有证据。

TS / TSX 的内嵌标准库将 `JSON.parse` 的结果声明为 `any`。连续读取不会为它建立开放索引或仓内属性声明。
在 TypeScript Go SDK v7.1.2 中，即使检查 `typeof data.key === "string"`，`data` 为 `any` 时，
`rows[data.key]` 中的键仍是 `any`。先把 `data.key` 保存为 `unknown` 局部变量，再检查该变量，
checker 可以在成功路径上给出 `string`。显式类型注解和可达写入也可为后续成员提供独立证据。
见[解码数据用例](../../tests/semantics/semantic_environment_test.go)和[静态分析的边界](../static-analysis-limits.md)。

`Graph.DynamicReceivers` 记录成员使用位置上已证明的动态访问，仅在成员绑定没有目标时用于解释缺口。
该证据不赋予未知值索引能力。
[运行时检查](#运行时类型检查)可在受保护的路径上进一步确定类型。
若对字段有[可达写入](#成员值流)，则根据写入来源求值。例如把仓内实例赋给 `value.item` 后，
`value.item.save()` 可以关联到实例方法。见[语义用例](../../tests/semantics/semantic_environment_test.go)。

交叉类型要在合并各部分的查找结果时确定优先级。例如 `{state: "ready"} & Record<string, never>`
的 `state` 来自显式声明。把开放索引的值也交给交叉运算，会把 `"ready"` 归约为 `never`，
使 `Extract` 误以为这个分支也满足 `{state: "idle"}`。因此签名选择区分开放和有限键域。若别名或类型实参的键域尚未求出，查找会等待该输入，
避免提前把其余部分的结果发布为完整选择。
[合并成员](../../internal/compiler/analysis/module/members.go)时，若同一交叉类型有具名成员或有限键匹配，
就移除只靠开放索引取得的候选。嵌套结果保留这一来源信息。联合类型的每个分支仍独立提供值类型。
见[判别字段回归测试](../../tests/semantics/typescript_discriminants_test.go)。

当 `table` 是 `Record<string, Row>`，而 `key` 来自分析范围外的包时，仓内仍有一条独立的证据。
只要读取命中，唯一的开放字符串索引就约束了值的类型。旧版分析保留可空的 `Row` 候选，后续 `?.save()` 可以产生最高为 `constrained` 的依赖。键本身的类型仍然未知。

求解器首次读取键时可能尚无结果。仅凭空结果发布候选，会在键收敛为具名属性或不适用的类型后留下无法撤回的关系。
[声明环境](../frontend/typescript.md#声明环境)已给导入的值或类型提供模型时，求解器等待实际键类型和读取位置的条件。
只有缺少模型时才考虑未知键的候选。此时必须独立验证[包导入和成员来源](../frontend/typescript.md#索引签名)，并排除具名成员、多签名、有限键域和过滤过的容器。
[中间事实测试](../../internal/compiler/pipeline/arguments_test.go)记录旧模型对两个操作数的依赖。
[SDK 测试](../../semantics/typescript/tsgo/provider_test.go)使用外部声明中的数值索引，验证合法下标的结果能调用字符串方法，未知属性不会得到该方法。

枚举 `Object.values(table)` 或 `Object.entries(table)` 时，TypeScript checker 选择标准库签名并给出值类型。
若输入含展开、条件表达式或 `??`，[适配器](../../internal/frontend/ecmascript/tsprogram/enumeration.go)还会核对各来源的索引值和具名属性能否支持选中的仓内成员声明。
例如 `Object.values({...rows, other})` 中，若 `rows` 的索引值和 `other` 分别来自两个类，即使它们都有同形的 `save`，也不能只采用其中一份声明。
各来源指向同一声明时可以保留依赖。直接写出的 `{}` 不贡献元素，空对象的别名不能据此跳过。
这项检查只约束依赖枚举值的成员选择。`entries` 的键、独立的形参注解和映射函数自行产生的值仍按各自的证据分析。
见[枚举来源测试](../../tests/semantics/ts_enumeration_test.go)。

### 数组元素类型

```ts
// api/list.ts
import { Item } from "../model/item"
export declare function list(): readonly Item[] | undefined

// app/use.ts
import { list } from "../api/list"
const items = list() ?? []
items.forEach((item, i) => items[i]?.save())
```

`app/use.ts` 只导入了 `list`。要定位 `Item.save`，求解器需要从返回类型得到数组元素，
再从回调签名得到索引类型，两份证据缺一不可。

1. 前端保留数组字面量中每个元素的位置和展开标记，
   下标读取保留接收者与索引表达式。空数组有自己的类型事实 `EmptyArray`。稀疏数组缺少完整的元素证据。
2. ArrayLiteral 和 Join 统一合并元素、条件分支和函数返回值。
   展开时先取一层[迭代元素](#迭代与位置投影)。`Item[]` 与 `[]` 合并得到 `Item[]`，不同的数组类型保留共同的数组层和元素的联合类型。
   全为空时仍得到空数组。非数组分支不能按空数组消去，未知分支会阻止推导。
3. [表达式求值](../../internal/compiler/analysis/module/expressions.go)按需读取数组和索引。已知数组的 `forEach`
   回调第二个参数是 `number`，所以 `items[i]` 可取得 `Item`。这只证明可能的元素类型，无法证明索引在界内。
   `Number` 和 `EmptyArray` 都留在 IR 中。`Item.save` 的调用证据进入文件和目录依赖。
4. 数组元素消耗 `TypeSteps`。求解器按首次读取顺序保留直接输入，输入较多时用索引去重。
   任一求解超出预算，整轮结果不发布。

局部空数组的元素类型随读取位置变化。例如 `const rows = []` 后依次执行
`rows.push(a)` 和 `rows.unshift(b)`，中间的读取只依赖 `a`，后面的读取同时依赖 `a` 和 `b`。
[成员值流](#成员值流)从读取点逆向遍历所有可达的插入，遇到原始定义停止。别名按复制时的定义匹配，
分支和循环中的同一写入只收集一次。原数组字面量仍为 `EmptyArray`。
求解器复用数组字面量的元素合并规则，为每个读取位置记录直接输入。未知参数或捕获改写使元素类型未知，
数组本身的证据仍可用于解析标准库成员。当前不推断长度、下标对应的具体值或任意函数对数组的副作用。

`rows.map(convert).join(",")` 只需要知道映射结果是数组。数组字面量和已选定的标准库签名都能独立证明这一点。
[求解器](../../internal/compiler/analysis/module/expressions.go)为 `join`、`length` 等不依赖元素类型的成员单独读取 `ArrayReceiver`。
即便 `convert` 的返回值未知，`join` 也能返回字符串，
而 `rows.map(convert)[0]` 仍需独立的元素证据。仓内同名方法按自己的签名求值。见[数组接收者用例](../../tests/semantics/semantic_environment_test.go)。

当数组本身流入别名、返回值或回调时，求解器先等待完整类型收敛。仍缺少元素类型时，
数组字面量和已选定的库签名可以独立证明数组。求解器把元素记为
`unknown`，唤醒依赖该值的读取。这个结果不能通过自身的使用反推出更具体的元素类型。
例如 `const ys = rows.map(convert)` 中，即便无法推导 `convert` 的返回值，
`ys.forEach((item, i) => rows[i].save())` 仍可使用数字索引 `i`，而 `item.save()` 缺少目标证据。
`any[]` 和 `object[]` 有明确的数组层，元素按 `unknown` 处理。未绑定的 `Missing[]` 仍缺少声明证据，
不能用它替代 `unknown[]`。单独的 `any` 或仓内同名方法也不能证明数组。

[类型运算测试](../../internal/compiler/analysis/types/arrays_test.go)覆盖空数组与未知值的区别，
[依赖测试](../../internal/compiler/analysis/inference/inference_test.go)覆盖重复读取和预算，
[端到端测试](../../tests/semantics/typescript_arrays_test.go)验证跨文件调用和三层图的证据。

### 迭代与位置投影

迭代有两个独立的问题。**每轮产出什么**由来源类型与消费方式共同决定，**跨轮传递什么**由循环或回调的状态约束决定。
对于 TS / TSX，SDK 负责迭代元素和状态的推导。
例如 `pair` 是类型为 `readonly [A, B]` 的参数，`for (const x of pair) x.save()` 逐个消费两个必选槽。
[适配器](../../internal/frontend/ecmascript/tsprogram/tuple_sources.go)逐槽核对仓内方法声明和实参，
全部通过后按声明去重。可选槽或变长槽无法提供这样的固定位置证据。

迭代 `await Promise.all([load(), other])` 的结果时，内嵌的固定元组签名保留了两个输入位置。
对 `Promise.allSettled`，读取 `x.value` 还要求 checker 已将 `x` 收窄到成功结果。
`flatMap` 的箭头函数直接返回 `[a, b] as const` 时，紧随其后的 `map` 也能按位置核对这两个来源。
若 `xs` 只有 `[A, B][]` 类型，`xs.flat()[0]` 的结果为 `A | B`，扁平化后的普通数组类型没有保留输入槽的位置。
仅凭这个联合类型不能把两份 `save` 声明都列为调用目标。见[迭代与集合用例](../../tests/semantics/typescript_iteration_test.go)。

在 TypeScript Go SDK v7.1.2 中，给定 `pending: Promise<Item>`，
`const [, item] = await Promise.all([missing, pending])` 的已选签名能保留输入元组
`[any, Promise<Item>]`，但结果可能退化为 `Promise<any>`。
[默认适配器](../../internal/frontend/ecmascript/tsprogram/binding_input.go)仅在确认内嵌的固定元组重载、
不可变绑定和原始实参位置后，向同一个 checker 查询该槽的 Promise 载荷。
[对照用例](../../internal/frontend/ecmascript/tsprogram/awaited_slot_test.go)排除了当前槽缺失、同名遮蔽、展开参数与嵌套 thenable。
SDK 能独立保留结果槽位后可移除此处理。

以下记录旧版投影规则及其回归目标。

Yield 每次消费一层。来源是联合类型时，每条分支都必须支持请求的协议，结果再合并。
适配器分别声明允许的来源（同步、异步或两者）以及是否对产出的值应用 `Awaited`。例如 TypeScript 的 `for await…of` 允许两种来源，并等待每轮产出的值。生成器退出时的返回值不参与循环变量推导。

```ts
// api.ts
import type { Item } from "./model"
export function inventory(): ReadonlyMap<string, Item> { throw 0 }

// use.ts
import { inventory } from "./api"
for (const [, item] of inventory().entries()) item.save()
```

`use.ts` 只导入 `inventory`。要把 `item.save()` 连到 `model.ts` 的 `Item.save`，
旧版适配器先确定 `entries()` 的接收者，
给出可迭代的 `[string, Item]`。Map 的两个类型实参可以直接复用为这个元组的两个槽位。
共享类型运算在 `inference` 中按使用方式读取事实。

| 使用方式 | 读取的事实 |
|---|---|
| `for…of` 和数组展开 | 消费一层迭代，得到本例的整个元组。直接迭代元组时才需要合并所有槽位的类型。 |
| `for await…of` | 从异步来源或同步来源取一个元素，再解开元素上的 Promise 层。 |
| `const [, item]` | 空位占据位置 0。只求解位置 1 的 `TypeArgument`，在原声明环境应用泛型替换。 |
| `pair[1]` 与 `rows[i]` | 元组需要确定的位置，数组需要数字下标。仅有迭代证据时无法推出下标访问。 |

**收集迭代结果时，先确定是否保留位置。** Collect
对普通迭代来源使用 `Yield` 推导数组元素。对元组则保留位置，推迟到消费某个槽位时才应用元素变换。

```ts
const [, rows] = await Promise.all([otherTask, loadRows()])
rows.flat().map(row => row.save())
```

若 `loadRows` 返回 `Promise<Row[][]>`，第二个位置的结果为 `Row[][]`。`flat()` 展开一层后，`map` 的回调参数为 `Row`。
直接迭代整个元组则需要核对所有元素来源。

TypeScript Go SDK v7.1.2 遇到未解析的相邻实参时，可能已确定输入元组，仍把 `Promise.all` 的结果推为 `Promise<any>`。
[临时适配](../../internal/frontend/ecmascript/tsprogram/binding_input.go)只在内嵌标准库的元组重载和无展开的数组字面量上，核对 `const` 解构位置与相应实参的类型。
两者须指向同一内嵌 `Promise` 实例类型。适配器向 SDK 查询这一层的结果，结果未知、可空或仍有 `then` 成员时保留缺口。
自定义 `Promise.all`、带默认值或剩余元素的目标不使用这项证明。SDK 能独立保留各输出位置后可移除适配。见[位置测试](../../internal/frontend/ecmascript/tsprogram/awaited_slot_test.go)。

库签名还可以给出收集后的元素类型。以 `Promise.allSettled` 为例，先等待当前槽位的值，
再将结果绑定到 `PromiseSettledResult<T>` 的 `T`。元组只在选中某个位置时应用这层替换，
普通迭代来源对元素类型应用一次。返回值外层的 Promise 与每个元素的状态保持独立。

[求解器测试](../../internal/compiler/pipeline/arguments_test.go)验证跳过的槽位未被读取。
每次投影计入 `TypeSteps`，合并全部槽位前先检查预算。所需槽位未知时停止当前推导。
内建签名只提供类型事实，[跨文件测试](../../tests/semantics/typescript_iteration_test.go)验证
`Item.save` 的调用和对应的文件、目录依赖。

### 解构与剩余绑定

解构中的普通绑定只取一个值，剩余绑定收集当前层尚未取出的部分。两者共享同一个输入位置。
语言适配器确定被取出的键或位置，
`inference` 按使用点求解复制的属性或序列中的元素。
对于[对象解构](../../internal/frontend/ecmascript/tsprogram/member.go)，变量初始化表达式、函数实参和迭代元素都能提供输入。
参数和 `for…of` 声明用当前层解构模式的范围查询输入类型。默认值仅在取值为 `undefined` 时生效，无法单独证明源属性归属。
在 `let { item: row } = await load()` 中，`item` 的读取指向返回类型的属性声明。
`row` 名称位置同时承载初始化表达式与首次写入。旧版投影限制初始化表达式只通过
[到达当前读取的写入](#局部值流)参与求解。未知改写或捕获导致来源不完整时，不能回退到初始值。

```ts
const { id: localId, ...details } = record
const [, ...items] = pair
```

- **对象**。`details` 是一次浅拷贝。[对象展开](#对象字面量)记录来源和复制位置，
  [成员过滤](#类型求值)排除原键 `id`。重命名和默认值不改变被取走的键。
  已排除的键可以直接证明缺失，后续展开 `details` 时不会遮住之前写入的同名键。
  其余键在解构位置读取[可达写入](#成员值流)，并保留源属性的声明位置。
  复制后对两个对象顶层属性的写入各自生效。
- **序列**。空位消耗一个位置。剩余元素从位置 1 开始，
  使用 TupleView 保留元组的原槽位和替换环境。
  `items[0]` 只读取 `pair[1]`。普通同步迭代来源按产出类型形成数组。
  联合类型先逐分支取剩余部分，再合并，避免把跳过的元素混入结果。

[流水线测试](../../internal/compiler/pipeline/arguments_test.go)检查未消费的槽位，
[跨文件测试](../../tests/semantics/typescript_iteration_test.go)验证复制时点、位置和声明证据。

### 声明类型

声明承载语义事实，绑定把使用位置连接到声明。求解器按需推导声明的类型，
由投影阶段把有证据的使用转成 Symbol 依赖。每个使用位置都可以在共享类型的基础上独立收窄。

```ts
// model.ts
export interface Service { run(): void }

// api.ts
import type { Service } from "./model"
export const service: Service = { run() {} }

// app.ts
import { service as client } from "./api"
export function start() { client.run() }
```

1. `names` 通过模块出口找到 `api.ts` 的 `service`，在 `client` 的 `NameBinding.ValueSite`
   中记录定义文件和名称范围。局部绑定也使用这个位置模型，即使它没有可发布的节点。
2. `inference` 从 `client.run()` 的接收者反向请求 `DeclarationTypeKey(api.ts, service)`。
   注解中的 `Service` 在 `api.ts` 解析。缺少注解时，语言规则可以指定初始化表达式作为输入。
   若初始化调用了工厂函数，声明类型就依赖该函数的签名或[返回摘要](#函数摘要)。
3. 定义文件内的读取和不同导入路径复用同一份声明类型。导入路径的置信度和控制流收窄只影响本次使用。
   泛型成员的实参也在使用处代入，`Box<A>.item` 和 `Box<B>.item` 共享成员声明，各自保留接收者的实参。
4. 成员选择得到 `model.ts` 的 `Service.run`。投影保留 `start` 到该方法的直接调用，
   连同使用位置的证据进入文件与目录依赖。求解器内部读取声明类型的动作不增加公共关系。

[声明类型规则](../../internal/compiler/analysis/module/declarations.go)沿用现有求解器和 `TypeSteps` 预算。
单文件事实只保留语法和绑定属性。补料时重新绑定并求解，缺乏独立依据的循环保持未知。
[阶段测试](../../internal/compiler/pipeline/passes_test.go)检查定义位置和求解依赖，
[跨文件测试](../../tests/semantics/typescript_declarations_test.go)检查重命名、遮蔽和补料。

### 接收者绑定

`this` 的类型取决于哪个函数或类成员绑定了它。同一方法和内部箭头函数共享这个绑定。
例如，`View` 在一个文件中定义，另一个文件中的工厂返回实现该接口的对象。

```ts
export interface View extends Omit<Fields, "privateKey"> {
  show(): string
}
```

```ts
function make(fields: Fields): View {
  return {
    ...fields,
    show() {
      const text = () => this.title
      return text()
    }
  }
}
```

1. 适配器从 `this` 向外找绑定点。
   箭头函数沿用外层绑定，普通函数建立新边界。这里的绑定点是 `show`，其接收者来自返回的对象。
2. 求解器按绑定点缓存 `ReceiverType`。
   显式 `this` 形参优先，类成员区分实例与类值。上下文函数签名也可以提供 `this` 形参。
   对象方法读取对象的期望类型，这里得到 `View`。只有缺少上下文时才读取字面量本身。
   已有上下文但证据尚未就绪时，等待依赖变化，避免把临时推断的成员加入结果。
3. [成员查找](../../internal/compiler/analysis/module/members.go)先查 `View` 的直接成员。
   确认缺失后，代入泛型实参并计算基类型，按 `Omit` 的键限制定位 `Fields.title`。
   选择结果保留原接收者 `View`。过滤后的基类型不产生 `View extends Fields` 关系。

当前支持未合并接口的单个、未遮蔽的 `Pick` 或 `Omit` 基类型。
循环依赖缺少独立证据时保持未知，成员查找沿用 `TypeSteps` 预算。
[阶段测试](../../internal/compiler/pipeline/passes_test.go)检查调用解析前的依赖，
[跨文件测试](../../tests/semantics/projected_receivers_test.go)检查接收者边界与成员目标。

### 表达式类型

同一段源码可以提供三类类型证据。求解器按使用位置分别读取它们。

| 证据 | 例子 | 消费方式 |
|---|---|---|
| 声明类型 `DeclarationType` | `const x: Base = value` | 读取 `x` 时优先使用书写的 `Base`。分支收窄只影响本次读取。 |
| 期望类型 `ExpectedType` | `{run: x => x.save()} satisfies Handler<Row>` | 从 `Handler<Row>` 的回调签名取得 `x` 的类型。显式形参注解优先。 |
| 表达式类型 | `value as Row`、`value satisfies Base` | 前者读取断言目标，后者读取原表达式的结果。外部上下文可以参与内部推导。 |

例如 `const result = {item: first()} satisfies Box<Row | Other>`。当 `first()` 返回 `Row` 时，
`result.item.save()` 的目标是 `Row.save`。若把 `satisfies` 换成 `as`，接收者就要按断言给出的联合类型查找。
断言提供的证据最高为 `constrained`，目标无法解析时保持未知。分析不检查赋值兼容性或运行时数据。

`rows[i + 1]` 需要对下标表达式求值。`+` 的任一操作数为字符串时，成功的运算产生字符串。
推导数字加法需要两侧都是数字。`-`、`*`、`/`、`%`、`**` 只要有一侧是数字，成功的运算就产生数字。
这里不推导 BigInt 运算，也不检查运算会否抛错。

对 `for (let i = 0; i < rows.length; i += step)`，前端先记录对 `i` 的读取，再记录写入。
更新表达式从[局部值流](#局部值流)取得到达该读取的写入。循环回边上的本次更新无法独立证明类型。
只有存在其他来源且全部为数字、步长也为数字时，更新才能保留数字类型。自增和自减的步长已知。
[下标回归用例](../../tests/semantics/typescript_collections_test.go)也覆盖了字符串写入和闭包改写。

[表达式求值](../../internal/compiler/analysis/module/expressions.go)与[上下文类型](#上下文类型)共用已有求解器。
[阶段测试](../../internal/compiler/pipeline/expression_typing_test.go)检查实际读取的操作数和元组槽位，
[跨文件测试](../../tests/semantics/typescript_typing_test.go)核对 O1、O2 的调用目标与依赖证据。

### 成员可选性

同一个 `Box<T>` 的不同使用点可以要求不同的成员集合和可选性。
`MemberRules` 在实例化时同时保留两种信息。成员过滤逐层叠加，可选性由最外层显式修饰决定。
例如 `Required<Partial<Box<Row>>>` 中的 `item` 是必选成员，其声明仍在 `Box` 中，读取结果仍为 `Row`。

- 对象展开只允许必选成员确定覆盖先前的同名写入。可选成员可能缺失。如果它是唯一可能的来源，仍可将读取连到声明。若它可能覆盖先前的写入，来源保持未知。
- 分支收窄在每个联合分支上读取当前使用点的可选性。
  `"key" in x` 为假时，可选成员仍有可能。只有必选标签的完整字面量集合才可用来排除分支。
- 实例化与[类型判等](../../internal/ir/values.go)保留这些差异，避免使用点之间相互影响。

### 泛型实例化

类型知识可以逐步补齐。即使只有 `Box<T>`，也能定位 `Box.current` 的声明。
只有要解析 `current.save()` 时，才需要进一步确定 `T`。类型系统按需对类型表达式做替换，
每一份推导结果仍保存在本轮 Semantic Graph 中。
`TypeReference` 统一表示按位置求解的实参和直接提供的类型。`TypeMapper` 保留从方法到接收者、再到外层声明的绑定。

```ts
interface Box<T> { current: T }
type View<U> = Box<U>
function create<V>(item: V): View<V> { return {current: item} }

create<Item>(item).current.save()
```

1. 名称绑定用声明位置和槽位标识[类型形参](../../internal/ir/values.go)。`Box`、`View` 和 `create` 可以使用同名形参，内层绑定优先。
2. 读取函数返回签名时，调用点提供显式或推导出的类型实参，别名保留它自身的应用位置。
   `Box.current` 仍是同一份声明。成员查找沿 `T → U → V → Item` 逐层取实参，每一步都在实参书写处解释名称。
3. [Substitute](../../internal/compiler/analysis/types/substitution.go) 按需读取 `TypeArgument` 事实，保留数组、Promise、成员限制和复合类型的结构。
   不同调用方共享声明，绑定环境参与结果判等。求解器按应用位置和槽位复用实参，沿用 `TypeSteps` 预算。
4. 只有能确定目标的路径才继续解析。缺少实参、无法解释的类型或无独立依据的递归可以保留部分知识。
   投影保留 `Box.current` 和 `Item.save` 等源码中的目标。实例化环境仅在本次编译中使用。

[Go 的字段选择](../../internal/frontend/golang/expressions.go)也复用这套替换。
Go 前端已把显式实参提取为带词法绑定的结构类型，适配器可直接提供 `TypeReference.Operands`。
嵌套应用先在外层环境中解释实参，再按内层声明建立绑定。结构类型携带剩余绑定，直到读取字段或容器元素。
共享运算只处理形参身份、实参与替换。嵌入路径、可寻址性和指针方法集由 Go 适配器判断。

继承成员分两步解析。先按成员名找到声明，再沿[唯一的继承路径](../../internal/ir/hierarchy.go)从声明所在的基类回到接收者。
例如 `Pair<T, U> extends Box<U>` 且 `Rows extends Pair<number, Item>`，读取 `Rows.current` 时，
`Box` 的第一个形参指向 `Pair` 的第二个形参，后者在 `Rows` 的基类子句中绑定为 `Item`。
多条路径即使指向同一声明，也可能提供不同实参。此时保留成员身份，停止依赖该路径的类型替换。
[跨层回归测试](../../tests/semantics/typescript_discriminants_test.go)覆盖字段、方法返回值和判别条件。

[类型运算测试](../../internal/compiler/analysis/types/substitution_test.go)覆盖延迟读取和预算，
[跨文件测试](../../tests/semantics/typescript_instantiation_test.go)覆盖多个实例、遮蔽、回调及三层图的证据。

### 类型求值

```ts
// api.ts
import { Row } from "./model"
export function load() { return [new Row()] }
export type Item = Awaited<ReturnType<typeof load>>[number]

// use.ts
import type { Item } from "./api"
export function save(item: Item) { item.save() }
```

`Item` 的类型依赖 `load` 的返回值。`inference` 从 `item.save()` 的接收者开始，查询 checker 在定义环境中求出的类型。下表分解了此例涉及的运算。

| 运算 | 本例的输入和结果 |
|---|---|
| `typeof load` | 绑定到 `load` 的声明，保留函数身份。 |
| `ReturnType` | 从 `load` 的签名读取推导出的返回类型 `Row[]`。 |
| `Awaited` | 逐层解开外部 Promise。本例直接保留 `Row[]`。 |
| `[number]` | 取得数组元素 `Row`。成员解析可以继续查找 `Row.save`。 |

对于 `Awaited<ReturnType<typeof api.client.load>>`，适配器把静态成员路径拆成
`typeof api`、`["client"]`、`["load"]`。若 `api` 是命名空间导入，先按导出名绑定
`api.client`。局部遮蔽和跨文件常量遵循值绑定规则。后续每一步都在上一步的类型上查找成员，
保留接收者的泛型实参。路径中断时保留未知，查询本身不会产生运行时调用。

表达式 `await load()` 也可以为后续成员访问提供接收者。返回 `Row | Promise<Row>` 时，
按分支分别保留普通值、解开 Promise，再合并为 `Row`。数组内部的 Promise 仍留在数组内。
若普通值分支声明了自定义 `then`，静态分析无法证明等待后的结果，停止沿该路径推导。

共享求值器区分两种依赖。

- **依赖泛型实参。** `type Value<T> = T["item"]` 保留运算。使用 `Value<Box<Row>>` 时，
  先在使用点做[类型替换](#泛型实例化)，再投影成员。其他实例继续复用原始表达式。
- **依赖分析事实。** 缺少返回值、成员类型或其他操作数时，当前使用点等待已有[工作队列](#固定点求解)调度。
  类型运算沿用 `TypeSteps` 预算。同一表达式和直接应用位置在当前递归路径上重复出现时停止展开。

成员过滤需要同时求出对象类型和键集合。

```ts
function submit(input: { token: string; secret: string; item: Row }) {}
type Hidden = "token" | "secret"
type Public = Omit<Parameters<typeof submit>[0], Hidden> & { page: number }
```

`Omit` 的槽位 0 读取 `submit` 的首个形参类型，槽位 1 在同一替换环境中求出完整的字符串字面量集合。两个操作数都就绪后才建立成员限制。
`Public` 保留 `item` 和右侧的 `page`。缺失、循环或开放的键集合都不能证明某个键应当保留。
过滤仅作用于当前类型实例，原声明仍可用于其他位置。

模块规则复用成员查找与函数签名。
查询方法类型会保留接收者的泛型绑定，查询形参会保留未知槽位。
类型求值不产生运行时的读取或调用证据。前例的跨文件调用来自 `item.save()`。

[阶段测试](../../internal/compiler/pipeline/evaluation_test.go)验证延迟读取和求解器输入，
[SDK 成员投影测试](../../tests/semantics/checker_projection_test.go)覆盖泛型返回值的成员选择和构图预算，
[跨文件测试](../../tests/semantics/typescript_evaluation_test.go)验证调用目标和三层依赖。

### 条件类型求值

条件表达式在使用点随泛型实参求值。
适配器记录检查类型、目标类型、两个结果分支和是否分配到联合的各个成员。
求值器读取检查类型和目标类型，用类型关系选择分支，只读取选中的结果。

```ts
type A = {kind: "ok", item: Row}
type B = {kind: "error"}
type Select<T> = T extends {kind: "ok"} ? T : never
type Pending<T> = Select<A | T>
type Ready = Pending<B>
```

`Select` 对联合逐项求值。`Pending<T>` 可以先保留 `A | Select<T>`。`T` 绑定到 `B` 后，
剩余分支归约为 `never`，`Ready` 得到 `A`。每次分配只重绑定被检查的形参。
目标和结果分支可继续引用该形参，同一声明的其他形参保留各自的实参。

| 求值证据 | 处理 |
|---|---|
| 可证明能赋值或不能赋值 | 分别选择真分支或假分支。 |
| 判断依赖尚未实例化的形参 | 保留未决表达式、当前分支和替换环境，后续实例化时继续求值。 |
| 缺少声明或成员类型等分析事实 | 暂不发布结果。读取的事实发生变化后由[工作队列](#固定点求解)重新调度。 |
| 规则不支持、证据不完整或出现无依据的循环 | 保持未知，不据此选择假分支。 |

未决表达式可以保存在 Semantic Graph。涉及联合接收者的成员操作仍须满足全部分支的证据要求。
[SDK 成员投影测试](../../tests/semantics/checker_projection_test.go)验证条件类型解包后的调用目标。

### 类型归约

`never` 表示已证明没有值。`T | never` 得到 `T`，`T & never` 得到 `never`。
`never[]` 仍然可以是空数组。缺失事实没有这些归约规则。

归约器检查相互冲突的标量和必选判别字段。
例如 `{kind:"ok"} & {kind:"error"}` 的 `kind` 没有共同取值，整个交叉类型归约为 `never`。
可选字段或不完整的字面量集合无法提供这项证明。

分配条件类型时，`(A | B) & (C | D)` 逐因子组合，每轮先排除矛盾分支并去重。
共享层用 `TypeSteps` 限制成员查询与结果写入。[预算测试](../../internal/engine/analysis_level_test.go)验证耗尽时不会发布部分结果。

### 联合类型筛选

TypeScript 适配器把 `Extract<T, U>` 和 `Exclude<T, U>` 表达为互换真、假分支的[条件类型](#条件类型求值)。
选中的结果为整个输入分支或 `never`。

```ts
type Result<T> = Meta & (({status: "ok"} & T) | {status: "error"})
type Success<T> = Extract<Result<T>, {status: "ok"}>
declare const result: Success<{items: Row[]}>
result.items[0].save()
```

筛选保留成功分支中的 `Meta` 和 `T` 的绑定。后续成员查找和数组投影可以继续得到 `Row.save`。
[跨文件测试](../../tests/semantics/typescript_filtering_test.go)检查调用和原始依赖证据。

判断字段能否赋值时要检查其完整声明类型。`status: "ok" | "error"` 无法赋给 `status: "ok"`，
即使运行时比较可以把某个值收窄到 `"ok"`。只有完整的属性列表才能证明字段缺失。若目标字段可选，只有源字段确定存在时才比较字段类型。
库回调遇到无法解析的谓词时沿用[原元素类型](#库签名实例化)，已证明为 `never` 的谓词则没有可用元素。

当 `Meta` 继承其他接口时，`"items" in result` 和 `Extract<Result<T>, {items: number}>` 都涉及继承属性。
前者检查属性是否存在，后者还要判断类型能否赋值。这些判断由 TypeScript checker 完成。
共享 IR 保存可验证的成员目标和显式继承关系，无需额外缓存每个接口的完整属性表。

### 泛型上界与成员查找

```ts
interface Entity { save(): void }
class Row { save() {} }
function keep<T extends Entity>(x: T): T {
  x.save()
  return x
}
keep(new Row()).save()
```

函数体内的 `x.save()` 指向 `Entity.save`，调用点的 `.save()` 指向 `Row.save`。
要同时保留这两条依赖，需区分三种事实。

| 事实 | 身份 | 在例子中的用途 |
|---|---|---|
| 类型参数上界 `TypeBound` | 声明位置和类型参数槽位 | 在 `keep` 的词法环境中解析 `Entity` |
| 查找成员时的类型 `ApparentType` | 由当前接收者和使用位置求得 | 用 `Entity` 查找 `save`，签名与 `x` 自身仍保留 `T` |
| 调用点实参 `TypeArgument` | 应用位置和类型参数槽位 | 将返回类型 `T` 实例化为 `Row` |

上界求解与表达式、成员选择共用 `inference` 的工作队列。
`U extends T` 让 `U` 的上界依赖 `T` 的上界。没有独立证据的循环保持未知。
ApparentType 保留具名应用的实参，遇到 `T[]` 先保留数组层，
取出元素后再按需读取 `T` 的上界。联合上界沿用成员访问处的路径条件。
上界查找计入 `TypeSteps`，经上界推导的目标置信度最高为 `constrained`。

上界不填补缺失的调用实参，也不触发子类型兼容性检查。
[跨文件测试](../../tests/semantics/type_bounds_test.go)覆盖成员、数组元素、分支收窄、遮蔽和三层图证据。

### 按需读取签名

[声明节点的签名](../ir/README.md#声明签名)用 `Parameter(slot)` 和 `Result(slot)` 按原位置读取形参与结果。
未知槽位不会改变后续序号。Go 的 checker 无法直接给出调用结果时，按声明和结果槽位查询。
例如 [`draft, row := Load()`](../../tests/cases/testdata/go/calls/declaration-signatures/) 中，
两个变量都有 `Save` 方法，槽位 0 和 1 分别对应 `Draft.Save` 和 `Row.Save`。

TS / TSX 的调用点推导由 checker 完成。默认适配器在 `inference` 阶段按需[查询签名](../../internal/frontend/ecmascript/tsprogram/query_input.go)。
对于 `visit(fn: typeof handle)`，适配器将唯一的 `handle` 声明记录在 `visit` 的形参槽位中。
回调的期望类型通过该槽位取得类型查询的输入。重复读取同一回调参数时，缓存同时提供查询所需的签名和表达式输入。
若无参函数显式声明返回 `ReturnType<typeof build>`，则在内嵌工具类型、被查询函数的唯一签名和实际调用结果都匹配时，
签名中保留 `ReturnType` 运算，调用结果记录类型实参及 `build` 的 `FunctionResult` 输入。
[查询签名](../../internal/compiler/pipeline/arguments_test.go)和[读取结果](../../internal/compiler/pipeline/evaluation_test.go)均不会调用被查询的函数。

以下推导规则保留为历史设计与回归目标。

### 泛型实参推导

```ts
function visit<T>(items: readonly T[], fn: (item: T) => void) {}
declare const rows: Row[]
visit(rows, row => row.save())
```

TS / TSX 使用 checker 在调用位置实例化的签名。`rows` 约束 `T` 为 `Row`，回调中的 `row.save()`
即可定位到 `Row.save`。调用结果为 `unknown` 时，适配器不会从局部字段重新推导类型参数。
例如 `select({...input, choices})` 中，若 `input` 的类型为 `unknown`，即使 `choices` 写在最后，
该展开也不合法。换成可展开的对象后，checker 可以从最后写入的 `choices` 推导元素类型。
见[属性推导用例](../../tests/semantics/type_arguments_test.go)。

以下记录共享签名约束的求解过程。

1. `signatures` 在声明环境中把 `items: readonly T[]` 编译成[签名约束](../../internal/ir/signatures.go)。
   要求解 `T`，读取第一个值实参并去掉一层数组。对于 `Box<T[]>`，先核对 `Box` 的声明身份，
   再读取它的第一个类型实参，最后去掉数组层。别名沿定义环境展开，重复的应用位置终止当前路径。
2. `inference` 通过调用点找到唯一的函数、方法或构造签名。
   需要回调的期望类型时，求解器读取该调用点的 `TypeArgument` 槽位。显式类型实参优先，
   即使无法解析也不会回退到值实参推导。
3. InferArgument 读取 `rows` 的类型 `Row[]`，得到 `T = Row`。
   同一槽位的约束必须全部满足且结果一致。缺失、未知或冲突时该槽位保持未知。
   约束构建和匹配消耗 `TypeSteps`，推导结果的置信度最高为 `constrained`。
4. 返回值、成员和回调复用相同的替换规则。求解器记录槽位对表达式的依赖，输入变化时重新求解。
   共享签名中的 `T` 始终保留。最终 `row.save()` 指向 `Row.save`，这条关系可以为文件和目录依赖提供证据。

构造签名的类型参数属于类。以 `class Box<T> { constructor(public value: T) {} }` 为例，
`signatures` 从构造器的第一个形参得到类参数 `T` 的约束。`new Box(row)` 和 `new Box(other)`
分别在各自的构造位置求解 `T`。读取实例字段或为构造器的回调提供上下文时，使用对应位置的替换环境。
构造调用的图目标仍是类，推导无需等待调用关系生成。

[标准库类型模型](../frontend/typescript.md#标准库类型模型)也可以直接声明构造约束。
例如 `new Map(entries)` 的两个槽位都先取[同步迭代元素](#迭代与位置投影)，再分别读取二元组的第一个和第二个位置。
只访问 `get` 的返回值时，求解器只需要值槽位，即使键未知也可以解析值的成员。
如果存在多个可能的二元组，先在每个分支投影同一位置，再合并结果。任一分支无法证明该位置时保持未知。

当数据和回调位于同一个对象中，属性名决定推导路径。例如

```ts
function select<T>(options: { choices: readonly T[], render: (item: T) => void }) {}
select({ render: item => item.save(), choices: rows })
```

签名为 `T` 记录“第一个实参 → `choices` 属性 → 去掉一层数组”的约束。
求解器在调用点读取 `choices` 的值，沿用对象展开的覆盖顺序和[成员值流](#成员值流)。
若 `rows` 是 `Row[]`，就得到 `T = Row`。`render` 中的 `item` 通过[上下文类型](#上下文类型)消费这个结果。
因而属性顺序不影响推导，求解器也无需先分析 `item.save()` 来猜测 `T`。
若形参还声明了 `recent?: readonly T[]`，直接传入的对象字面量没有展开或动态键时，
求解器能确定是否省略了 `recent`。省略的可选字段不参与推导。写出的字段仍须有类型并且与 `choices` 一致。
属性投影只提供类型证据，不产生对 `choices` 的隐式读取关系。索引签名本身无法证明某个具名属性存在。

交叉类型的每个组成部分都约束同一个实参。例如 `{ items: { value: T }[] } & { visit(x: T): void }`
可以从 `items` 的元素属性推导 `T`，再传给 `visit` 的回调。多个来源必须一致，缺失或冲突时保留未知。
联合类型的实参可能只满足一个分支，不能沿用这条规则。

当形参使用具名接口时，调用签名和接口各自描述一段推导路径。

```ts
interface Menu<V> {
  choices: readonly V[]
  render: (item: V) => void
}
function choose<T>(options: Menu<T>) {}
choose({ render: item => item.save(), choices: rows })
```

`signatures` 将 `choose` 的 `T` 关联到 `Menu` 的第一个类型实参，
再将 `Menu` 自己的 `V` 关联到 `choices` 的元素类型。两组约束各自在声明处编译一次。
`inference` 根据调用点的实参类型选择证据。

- 实参也是 `Menu` 的实例时，直接读取对应槽位。槽位尚未求出时等待它，避免从字段推导出另一份结果。
- 对象字面量或其他声明的值在旧版分析中可以通过字段约束提供证据。
  本例从 `rows` 得到 `V = Row`，再得到 `T = Row`。回调形参和方法的[接收者](#接收者绑定)都能使用这个结果。
- 多个同优先级的字段约束同一个槽位时要求结果一致。递归展开途中再次遇到同一接口，当前路径保持未知。
  期望结果仍按声明身份匹配。这里仅求解类型参数，不检查整个对象是否满足接口。

形参还可以从索引签名或回调结果提供约束。`collect<T>(xs: Record<string, T>)` 从实参的字符串索引读出 `T`。
`select<U>(fn: (row: T) => U)` 则从实参函数的返回值读出 `U`。在 `new Repo<Row>().select(convert)` 中，
类的 `T` 来自构造表达式，方法的 `U` 来自 `convert`。两个位置的槽位 0 各有自己的声明身份。

回调的返回类型可以出现在推导路径的中间。

```ts
interface Source<V> { load: () => Promise<V[]> }
declare function collect<T>(sources: readonly Source<T>[]): Promise<T[]>

const rows = await collect([{ load: async () => [new Row()] }])
rows[0].save()
```

1. `signatures` 为 `collect` 记录数组元素到 `Source` 第一个槽位的路径。`Source` 的声明为该槽位提供另一段路径，
   依次读取 `load` 属性、函数返回类型，再去掉 Promise 和数组层。
2. `inference` 在实参处得到对象字面量，沿这两段路径读取 `load` 的返回注解或[可达返回值](#回调返回类型)。
   本例得到 `Promise<Row[]>`，于是 `V` 和 `T` 都绑定到 `Row`。如果数组中有多个候选回调，每个候选都要能提供返回类型。
3. `rows[0].save()` 可以解析到 `Row.save`。读取签名只增加求解依赖，调用点仍由源码决定。
   见[分阶段用例](../../internal/compiler/pipeline/arguments_test.go)。

当回调同时接收和返回同一类型参数时，反推可能形成循环。例如 `seed: T` 与 `update: (x: T) => T`。
求解器先按签名和已传入的实参位置选择证据。`seed` 独立提供 `T`，`update` 的参数可以消费这个结果。
即使 `seed` 尚未求出，也不会先用 `update` 的返回值填入槽位。缺少独立来源时才采用这类回调结果。
同级来源必须全部求出且一致，字段顺序和事实到达顺序都不影响选择。

某个槽位没有值实参约束时，求解器还可以将声明的返回类型与调用点的[期望类型](#上下文类型)匹配。
显式实参、值实参约束、期望结果的优先级由签名和调用语法决定。高优先级输入未就绪或互相冲突时，
保留未知，避免较早到达的低优先级事实污染求解结果。返回类型可以直接引用 `T`，也可以通过
`Box<T>` 的同名义类型实参或返回函数的参数和结果槽位提供证据。

[SDK 成员投影测试](../../tests/semantics/checker_projection_test.go)覆盖多种实参形状和构图预算，
[流水线测试](../../internal/compiler/pipeline/arguments_test.go)检查调用分类之前的事实，
[跨文件测试](../../tests/semantics/type_arguments_test.go)检查 O1、O2 的目标与依赖证据。

### 泛型默认实参

类型参数的[上界](#泛型上界与成员查找)约束泛型声明中的使用。默认类型提供省略实参时的实例化规则。

```ts
interface Task<Input, Prepared = Input> {
  run(item: Prepared): void
}
function define<Input, Prepared = Input>(task: Task<Input, Prepared>) {}
define<Row>({ run: item => item.save() })
```

`define<Row>` 只写了槽位 0。要确定 `item` 的类型，先从 `Task.run` 回到 `define` 的 `Prepared`，
再在 `define` 的声明环境中读取默认表达式 `Input`，最终由这次调用提供 `Row`。
另一处 `define<Row, Other>` 直接采用 `Other`。两个调用共享符号声明，各自保存替换环境。

1. 旧版适配器按声明和位置记录类型默认实参。[签名](../../internal/ir/signatures.go)保持符号形式，
   直到某个位置需要默认值，求解器才用 `TypeDefault` 读取模板。类型中引用的名字在声明文件中绑定。
2. 调用点区分省略和未知。显式类型实参列表只允许后续省略的位置使用默认值。
   没有显式列表时，先检查实际传入的值和期望结果提供的推导约束。任何被选中的来源仍在求解或存在冲突时，都保留未知。
   对于无法反推的输入形状，也要保留哪些实参可能影响该位置，防止提前采用默认值。
3. [DefaultArgument](../../internal/compiler/analysis/types/substitution.go) 用已经确定的前序位置实例化模板。
   若 `U = Box<T>`，读取 `Box` 的成员时仍然只可见 `U` 之前的实参。自引用和向后引用都不能提供证据。
   模板读取与类型替换共用 `TypeSteps` 预算。

[类型系统测试](../../internal/compiler/analysis/types/substitution_test.go)验证预算和替换环境的隔离，
[流水线测试](../../internal/compiler/pipeline/arguments_test.go)验证按需读取的依赖，
[跨文件用例](../../tests/semantics/typescript_instantiation_test.go)验证调用、别名、继承与回调中的目标。

### 库签名实例化

[声明摘要解码](../../internal/frontend/ecmascript/declaration_types.go)属于 ECMAScript 适配器。
解码时按 SDK 声明的形参数量检查显式类型应用，例如 `Map<K, V>` 有两个槽位，`Set<T>` 有一个。
调用点的重载、迭代、回调和 Promise 结果由项目 checker 求解。共享 IR 保存使用点的成员选择、来源和调用证据。
见[标准库类型模型](../frontend/typescript.md#标准库类型模型)和[跨文件测试](../../tests/semantics/checker_projection_test.go)。

### 函数值绑定

```ts
// model.ts
export class Item { save() {} }
export function fetchItem(): Item { return new Item() }

// app.ts
import { fetchItem } from './model'
export function run() {
  const load = fetchItem
  load().save()
}
```

这个例子区分三份证据。名称 `load` 指向局部变量，调用 `load()` 需要函数来源，读取 `save` 需要接收者上的成员声明。
TS / TSX 的 checker 在使用点选择成员。对直接调用的结果，适配器还会核对 checker 与名称绑定给出的函数身份。
上例中，适配器沿 `const` 初始化值找到 `fetchItem`，核对签名的声明位置后采用 `save` 的选择。见[别名与冲突测试](../../tests/semantics/ecmascript_checker_test.go)。

[直接调用解析](pipeline.md#调用解析的证据)在调用分类后按需读取成员、接收者线索和函数值。
[模块语言](../../internal/compiler/analysis/modulecall/calls.go)对已选中的方法直接提供声明。已知成员中的函数值只能取自该选择。
普通名称及计算得到的操作数按需追踪[函数值来源](../../internal/compiler/analysis/modulecall/callables.go)，
只在本轮分派中缓存结果。对 Python 的多条到达定义，沿 `ValueFlow.WriteSources` 找到每次赋值的右侧，
所有分支都有依据时才合并并去重。遇到循环别名或未知来源就停止。
[阶段测试](../../internal/compiler/pipeline/callable_values_test.go)覆盖完整和缺少导入文件的输入。每条写入调用点的证明只消耗一次调用证据预算。

Go 在声明顺序确定后，通过 `ValueFlow.FunctionLiterals` 将完整的函数表达式范围映射到声明。
`CallableBinding` 保存调用点的目标，`Call.CalleeSpan()` 区分计算得到的被调用表达式与其内部的调用。
例如 `func(){ work() }()` 产生两条调用，外层调用指向函数字面量，字面量内部调用指向 `work`。
[Go](../../internal/frontend/golang/callables.go) 对具名函数保留多次赋值提供的候选，
对字面量要求能直接定位表达式或通过[稳定的局部绑定](../frontend/go.md#语言能力与限制)追溯到它。
需要接收者的调用仍由成员选择解析。表达式可以使用函数的签名，即使所在闭包没有可发布的调用归属。
Go 的 `callables` 在结果推导前建立候选，`inference` 和 `calls` 共用这份证据。

### 方法值与调用签名

> 以下 TS 示例保留为回归目标。成员选择由 SDK 提供，调用目标取决于适配器实际提供的值来源。

```ts
interface Service<T> { load(): T }
interface Options<T> { load: () => T }

function run(s: Service<Item>, options: Options<Item>) {
  const f = s.load
  f().save()
  options.load().save()
}
```

函数值分析分别回答两个问题。调用表达式能取得什么类型？源码把哪个声明的值交给了这次调用？

| 表达式 | 推导所用的事实 | 跨声明关系 |
|---|---|---|
| `s.load` | checker 在读取处选择方法，实例化接收者的 `T → Item`。 | 读取 `Service.load` |
| `f()` | 方法签名在调用点实例化，结果为 `Item`。若方法自身还有类型参数，由本次调用提供。 | 调用 `Service.load` |
| `options.load()` | 属性的函数类型给出结果 `Item`，具体函数未知。 | 读取 `Options.load`，保留调用目标缺口 |
| 两处 `.save()` | 各自的接收者类型均为 `Item`。 | 两个位置各自调用 `Item.save` |

下面两种 TS 和 TSX 写法使用相同的函数值推导规则。

```ts
const pick = options.pick ?? defaultPick
const first = await pick(items)
const second = await (options.pick ?? defaultPick)(items)
```

两种写法都先取各分支的函数签名，再在调用处合并返回类型。若两种签名都返回
`Promise<Row>`，后续的 `first.id` 和 `second.id` 都能绑定到 `Row.id`。
若 `options.pick` 只有函数类型，仍然保留调用缺口，不能只发布对 `defaultPick` 的调用。
对于 `(flag ? a : b)()`，两个分支都能追踪到具体函数值时才发布候选调用。
`(() => load())()` 的外层调用指向箭头函数，内层调用单独指向 `load`。
完整表达式的范围标识这次取值，函数体内的标识符保留自己的词法位置。
见[调用目标测试](../../tests/semantics/callable_binding_test.go)和[返回值测试](../../tests/semantics/typescript_value_flow_test.go)。

回调形参、泛型实参和调用结果共用签名。在 `xs.map(s.convert)` 中，`map` 的结果依赖 `convert` 的返回类型，
传递方法的源码位置只产生读取关系。`typeof fn` 和索引访问类型也能提供签名，不能单凭签名生成指向声明的调用边。
多条路径可以选中同一声明，却产生不同的结果类型。例如 `a` 和 `b` 分别是 `Service<Row>` 和 `Service<Other>`。

```ts
let load: () => Row | Other = a.load
if (flag) load = b.load
const saved = load
load = replacement
saved().save()
```

1. O1 从 `saved()` 沿复制链反向保留 `load` 的写入。[到达定义](#到达定义)在复制位置取值，后续改写不会改变 `saved`。
2. 分别追踪 `a.load`、`b.load` 的来源。按接收者独立实例化两个签名，再合并结果为 `Row | Other`。
   只有每个分支都提供 `save` 时才能解析下游调用。条件表达式和具名回调使用同样的合并规则。
3. `calls` 按声明去重，对 `Service.load` 只发一条调用边。某个分支只有签名时，保留可推导的结果，省略不完整的目标集合。
   反过来，目标全部已知但有返回类型未知时，保留目标，停止下游推导。

[阶段测试](../../internal/compiler/pipeline/callable_values_test.go)检查求解依赖，[跨文件测试](../../tests/semantics/callable_values_test.go)核对三层图的证据。

### 属性中的函数值

同一个成员名可以同时有声明证据和多个可达值。[引用绑定](../../internal/compiler/analysis/module/references.go)优先使用
`PropertyReferences` 中的声明，缺少独立声明时再使用 `Selections`。值传播和调用解析仍使用各条路径的选择结果。
对[更新后的字段](../../tests/cases/testdata/typescript/properties/spread-update/)，图保留实际提供值的字面量键及其声明和归属边，读取只绑定到共享的字段声明。
要把调用指向具体函数体，还需要能验证的函数值来源。
[JavaScript 的别名写入](../../tests/cases/testdata/javascript/calls/instance-fields/)与
[TypeScript 的实例替换](../../tests/cases/testdata/typescript/calls/instance-fields/)复用同一条规则。
调用点先找到当前接收者，再检查能到达该点的成员写入。已知覆盖发生但无法确定新值时，保留声明依赖，停止沿旧方法传播。
例如 `class Task { readonly run = () => work() }` 中，TS 适配器记录字段、初始化表达式与函数体，
[调用解析](../../internal/compiler/analysis/modulecall/calls.go)沿这些位置确认目标。仅有函数类型注解无法证明实现。
适配器用 `FunctionLiterals` 记录函数体归属。即使可变字段、静态字段或构造器中的赋值使初始化值无法证明后续调用，
函数体内的依赖仍归属该函数。只有满足稳定性条件的字段才把初始化值记为[调用解析的依据](../frontend/typescript.md#成员选择与调用证据)。

TS / TSX 将静态成员访问和对象解构投影为同一类读取。解构中的属性名供 checker 确认源声明，
局部名称接收该位置读到的值。例如：

```ts
const task = { run: load }
const pair = { task }
const { task: { run: old } } = pair
if (flag) pair.task.run = refresh
old()
task.run()
```

`old()` 只调用 `load`。`pair.task` 和 `task` 指向同一个对象，`task.run()` 可以调用 `load` 或 `refresh`。
[单文件投影](../../internal/frontend/ecmascript/member_flow.go)用稳定的对象来源和静态键标识成员，
[到达定义](#到达定义)为每次读取保存仍可达的初值或写入。普通赋值先求接收者和右值，再替换旧定义。
任一分支缺少来源时保留调用缺口，后续确定的赋值可以重新建立证据。
读取嵌套成员时还要核对每一层接收者。例如 `const prior = pair.task` 后替换 `pair.task`，
`prior.run()` 仍从原对象取值，重新读取的 `pair.task.run()` 沿新定义取值。
若动态键或跨函数写入使父属性的值无法确定，新的读取和转发实参都不能沿用旧对象上的写入。
嵌套赋值在求接收者时确定可能写入的对象，在右值求值后才使这些对象的旧值失效。
对仅执行一次形参间赋值的同步函数，分析器按同一次调用配对接收者和右值。
`FlowCall` 保留实参求值后的调用位置。适配器根据本轮绑定确认唯一写入后，
[控制流降低](../../internal/compiler/analysis/flow/lower.go)把它和普通赋值放在同一条处理路径上。
正常返回后读取新定义，异常处理器可能同时观察到写入前后的定义。跨轮复用的单文件事实只保存调用位置。
逐层转发时，两项实参沿同一个调用点换位。只有每层都能证明无条件转发，
并且父属性已换成独立对象时，才恢复原对象在这次写入之前的到达定义。
去掉括号和类型断言后仍为字符串字面量的键可以确定，变量的类型断言不提供运行时键值。
成员的声明选择仍供导航使用。改写方法不会让旧方法参与实参绑定，后续链式调用仍需要独立的 checker 证据。

[跨函数写入](../../internal/frontend/ecmascript/setter_flow.go)要恢复调用目标，读取处必须只有该次调用写入的定义，且对象和键都匹配。
捕获写入、动态键和无法唯一定位的别名可能使旧值失效。解构默认值和 rest 不提供调用证明。
见[到达定义与调用阶段](../../internal/compiler/pipeline/member_dispatch_test.go)和[三层图及补料验证](../../tests/semantics/typescript_member_dispatch_test.go)。

### 接口实参分派

```go
type Sink interface { Send() }
func Apply[T Sink](first, second T) { second.Send() }
func Boot() { Apply[Sink](A{}, B{}) }
```

假设 `A` 和 `B` 都实现了 `Sink`。在 `Apply` 内，`second.Send()` 的直接目标是 `Sink.Send`。
两个形参实例化后的类型相同，原始类型也都是 `T`。只有 `second` 的入口位置能把这次调用与第二个槽位对应起来。

1. [Go 适配器](../../internal/frontend/golang/interface_arguments.go)检查预绑定函数的实参可赋值性，
   复用[完整方法集匹配](../../internal/frontend/golang/method_contracts.go)。同一份方法对应表可供多个槽位引用。
   实例按声明分组，使用 `types.Identical` 判等。例如 `Sink[int]` 与 `Sink[string]` 可以共享方法声明，实例仍不同。
   对特化后的形参保留原始类型 `OpenParameterType` 和声明位置 `ParameterOrigin`，对稳定接收者别名保留形参来源。
2. 准备阶段只按必然占用的槽位和方法候选数下界限制展开。下界已超额时保留首个越界组，停止后续方法集匹配。
   最终是否接纳实参由[调用解析](pipeline.md#调用解析的证据)决定。截断的输入无法在提高额度后继续使用。
3. [实参绑定](../../internal/compiler/analysis/flow/arguments.go)用绑定前的证据额度限制接口槽位数。
   只有调用目标唯一、确认为包函数或导入函数、实参通过检查时，槽位才计入上限。重复注入分别计数。
4. [接口分派](../../internal/compiler/analysis/flow/interface_dispatch.go)从图上读取这些调用的槽位，按契约方法建立临时候选索引。
   同一实现、形参特化和可见范围只保留首个注入位置。候选数受绑定回调实参后的剩余额度限制。
   候选收集完成后，分派按调用的原始序号查找接收者。索引只在这次 Pass 内有效，检查点恢复后从图上重新推导。
   具体接收者要求实例相同，开放接收者还要与原始类型和形参来源一致。测试调用可以使用投影到生产视图的接收者，
   测试注入或测试实现不能用于生产调用。未知实例不证明匹配。
   每次调用按实现去重，在契约目标之后追加 `speculative` 的 `interface_argument` 证据。本例追加 `B.Send`，
   证据位置是 `Boot` 内的注入调用。候选本身不扣费，写入调用目标时由 `BindCall` 计费。

[纯 IR 测试](../../internal/compiler/analysis/flow/interface_dispatch_test.go)只提供直接目标及两侧证据，
[阶段测试](../../internal/compiler/pipeline/arguments_test.go)核对 SDK 的投影和消费顺序，
[跨包测试](../../tests/semantics/go_interface_calls_test.go)从文件和目录依赖回查同一条调用关系。

### 跨函数值流

Go、JS 和 TS 都可以沿 `Main → Forward → Run` 传递同一个函数值。
[跨文档用例](../../tests/semantics/parameter_dispatch_test.go)把 `Main` 和 `Work` 放在应用目录，把 `Forward` 和 `Run` 放在 API 目录。

```go
func Main() { api.Forward(Work) }
func Forward(f func()) { Run(f) }
func Run(cb func()) { cb() }
```

```ts
function Main() { Forward(Work) }
function Forward(f: () => void) { Run(f) }
function Run(cb: () => void) { cb() }
```

两种写法都在 `Run` 的 `cb()` 处生成一条到 `Work` 的 `speculative` 调用。
`callable_argument` 证据指向 `Main` 写下的实参 `Work`。`Run(f)` 只是转发，不能覆盖最初的注入位置。
Document 与 Directory 的依赖都能回查这条 Symbol 关系。若另一个调用者传入来源未知的函数，合并就会失败。

[Go](../../tests/cases/testdata/go/calls/forwarded-callbacks/) 和 [TypeScript](../../tests/cases/testdata/typescript/calls/forwarded-callbacks/) 示例中，
两个调用者分别传入 `forward(skip, load)` 和 `forward(skip, save)`。
`forward` 只转发第二个形参。沿[反向调用索引](../ir/README.md#反向调用索引)读取槽位 1，可得到 `load` 和 `save`。
每次调用按可追踪的形参数量计入 `Evidence`，额度不足时整次调用都不写入索引。

#### 回调来源求解

[CallbackSolver](../../internal/compiler/analysis/flow/callbacks.go)从一次读取出发，按需从调用规则取得一步 [CallbackSource](../../internal/ir/callbacks.go)。
规则根据 IR 判断这次读取是否有效，并给出直接绑定或下一步的输入。求解器负责沿输入递归、检测循环、合并候选和确定证据位置。

| 单步来源 | 求解方式 |
|---|---|
| `CallbackBinding` | 仓内声明提供 `constrained` 的 `callable_binding` 证据。 |
| `CallbackForward`、`CallbackAlias` | 前者沿用全部证明。后者遇到唯一直接绑定时，把证据移到写下别名的位置。 |
| `CallbackArguments` | 沿形参入口的 `ArgumentBinding` 按槽位读取实参。首次注入直接绑定时改为 `callable_argument`，后续转发保留原证据。明确拒绝的调用跳过，缺失实参使合并失败。 |
| `CallbackAlternatives`、`CallbackResult` | 所有分支都要能解释。普通分支保留各自证据，[工厂结果](#返回值来源)把证据改为生产该值的调用位置和 `callable_result`。 |
| `CallbackEmpty`、`CallbackUnknown` | 已知空可与其他候选合并。全部调用被拒绝时结果也为空。没有输入、来源未知或转发循环都会阻止整组合并。 |

求解缓存只在同一批调用和写入事实内有效。Go 的读取身份含位置、直接字段所属声明和键。
JS / TS 还区分选择路径、调用帧和是否读取初始值。检测递归时忽略不断增长的选择路径，仍区分调用帧。
候选按输入顺序保留，直到发布时才按语言规则处理重复项。见[纯 IR 测试](../../internal/compiler/analysis/flow/callbacks_test.go)。

每次准入的读取消耗一步 `FlowSteps`，Go 的缓存命中免计。合并每组输入时按该组的候选个数计费。
直接转向另一读取和改写别名位置无需合并。调用规则枚举到达定义、实参或返回位置的开销另计。
实参绑定和调用证明消耗 `Evidence`。Go 在写入前检查整组额度，JS / TS 按目标、来源位置和依据去重后逐项写入。

#### 语言规则

```go
type Job struct{ Run func() }
func Use(job Job) { job.Run() }
func Start() {
    Use(Job{Run: load})
    Use(Job{Run: save})
}
```

在 Go 中，`Run` 的类型给出了调用签名。两个调用点分别传入 `load` 和 `save`，
因此 `Use` 的函数体对两个实现都有潜在依赖。调用边定位在 `job.Run()`，
每条边的 `callable_argument` 证据定位在提供相应函数的实参。

1. [Go 适配器](../../internal/frontend/golang/extract_calls.go)按 AST 词法对象确认稳定来源，
   将调用、复制和入口形参分别记录为 `CallResult`、`AliasValue` 和 `ParameterSites`。
2. [实参绑定](../../internal/compiler/analysis/flow/arguments.go)读取唯一绑定且置信度至少为 `constrained` 的调用。
   按被调声明登记一次调用位置，各形参入口按槽位读取。固定参数表要求实参数与槽位数一致。
   无法对齐的调用保留为未知输入，避免只采信其他调用方。
3. [Go 回调分派](../../internal/compiler/analysis/checkedcall/callbacks.go)检查尚有缺口的调用。
   SDK 的调用有效性、字段归属与接收者逃逸决定哪些来源可以交给共享求解器。

对结构体字段，分派按接收者的值来源追踪 `MethodResult`。选择器和 `ObjectValue` 所属的结构体声明必须一致。
例如 `Use(Job{Run: load})` 与 `Use(Job{})` 都到达 `job.Run()`。后者省略的直接字段为零值，
没有候选目标。前者为 `load` 提供一条 `callable_argument` 证据。如果所有输入都省略该字段，调用仍保留缺口。
未知输入会阻止合并。调用接收者未经过参数时，稳定初始化值提供 `callable_binding` 证据。
字段的读取关系单独指向声明。见[阶段测试](../../internal/compiler/pipeline/parameter_dispatch_test.go)。

对于 JS / TS / TSX，[SDK 语法投影](../../internal/frontend/ecmascript/flow.go)在单文件提取时保留参数入口、实参表达式、对象键值和分支。
checker 先选出成员声明。进入调用解析后，共享控制流和到达定义将读取关联到入口参数或稳定的初始化值。
同一实现由多个位置传入时，保留每个位置。调用参数数量不匹配、展开导致位置不确定、写入来源未知、
转发成环、任一输入来源未知时，[分派](../../internal/compiler/analysis/modulecall/dispatch.go)保留缺口。
例如 `replace(box)` 通过形参改写 `run` 时，本轮分析沿实参和别名回到 `box`，
对后续读取放弃 `box.run` 的初始化值。即使后面的可选参数或默认参数被省略，已提供的实参仍可能被改写。
若 `box` 在本次调用中新建，且同一函数体内的 `const before = box.run` 先于所有可能改写该键的调用，
`before()` 仍指向复制时的目标。调用效果发生在实参求值后。循环前的快照先于循环内的调用，
循环内的读取则可能遇到上次迭代的写入。跨函数体读取和可能反复传入的形参也缺少顺序保证。
见[写入前后的快照验证](../../tests/semantics/typescript_member_dispatch_test.go)。
读取和写入沿相同的[返回值来源](#返回值来源)追踪。
若 `identity` 原样返回形参，`replace(identity(box))` 也会使 `box.run` 失效。
其他实例和同一对象的其他已知键仍可独立取证。
显式 `this` 不占运行时槽位。解构模式和 rest 参数占位，但不提供可调用的入口。

测试文档向非测试函数注入的替身只属于测试上下文。实参绑定按本轮 [TestTag](../document.md) 跳过
这类输入，保留测试调用生产函数的原始依赖。见[阶段测试](../../internal/compiler/pipeline/parameter_dispatch_test.go)
和[跨文档用例](../../tests/semantics/parameter_dispatch_test.go)。

### 上下文类型

`store().visit(row => row.save())` 中，`store()` 的结果类型从函数流向调用方，
`row` 的期望类型（Expected Type）则从 `visit` 的形参签名流向实参中的回调。
当前两个方向的类型信息均由 [TypeScript checker](../frontend/typescript.md#编译器提供的接收者类型) 处理。
`store` 的返回类型既可以是具名接口，也可以是内联对象类型 `{ visit(fn: (row: Row) => void): void }`。
两者都需要前端保留方法的形参和返回签名。
嵌套对象内的泛型方法也能提供签名。对 `Handler<T>.handle<U>(box: Box<U>, value: T)`，
外层实例提供 `T`，内层 `U` 保留自己的声明身份。分析器仍能定位 `Box` 上的已知成员，或借助 `U` 的上界查找成员。
[回归用例](../../tests/semantics/typescript_context_test.go)也覆盖了重载无法唯一确定的情况。

对于[从对象和键推导签名的工厂](../frontend/typescript.md#声明环境)，返回的泛型实例先记录原始调用位置。
只有消费该签名的方法需要上下文时，求解器才读取该位置的 `TypeArgument`。它从对象和字面量键推导成员类型，
回调实现不参与推导自己的输入。这样即使接收者先于成员签名到达，后续求值也能保持同一实例的身份。
[中间事实测试](../../internal/compiler/pipeline/passes_test.go)分别检查实参来源和回调的依赖。

1. 旧版适配器为表达式记录直接上下文。注解提供起点，调用实参、属性、
   数组元素、形参和返回表达式各自保留一步投影。括号与条件分支沿用外层期望类型。
2. 调用位置通过 `CallableBinding` 或成员选择确定唯一声明。
   [ArgumentBinding](../../internal/ir/calls.go) 用调用位置、声明和槽位查找形参类型。
   此时尚未发布调用边。Go 的 `arguments` 在调用分类后复用相同的槽位模型。[接口分派](#接口实参分派)直接读取检查器提供的槽位和方法对应。
3. `row.save()` 需要接收者时，`row` 的绑定读取 `ExpectedTypeKey`。
   上下文规则 在签名定义处解释回调形参类型。
   如果 `store()` 的返回类型尚未确定，求解器等待成员选择产生证据，再调度读取它的任务。
4. 未使用的回调形参不触发求解。期望类型与普通表达式共享 `TypeSteps` 预算。
   只有回调体内有证据的使用才产生相应的 Symbol 依赖，传入回调本身不证明它已被调用。

同一个回调可以从不同位置获得签名。

```ts
type Handler = (row: Row) => void
interface Hooks { run: Handler }
function setup<T extends Hooks>(hooks: T): T { return hooks }

const factory: () => Promise<Handler> = async () => row => row.save()
function replace(hooks: Hooks) {
  hooks.run = row => row.save()
}
const configured = setup({ run: row => row.save(), label: "daily" })
```

- 异步返回表达式先读取显式返回注解，缺少注解时读取外层函数的期望签名。解析别名并替换泛型后，
  Awaited 解开外层 Promise，内层箭头函数得到 `Handler`。
  同步函数保留 Promise，数组中的元素也保留自己的包装。
- 简单赋值和逻辑赋值（`??=`、`||=`、`&&=`）从左侧声明读取契约。变量和形参读取声明类型，静态成员从接收者类型查找属性。
  前一次写入的值不能充当下一次写入的契约，回调参数自己的注解优先。
- 调用的形参直接写作 `T` 且需要从当前实参推导时，字面量先从[泛型上界](#泛型上界与成员查找)得到 `Hooks`。
  如果反过来先读本次调用的 `T`，回调就需要从它所在的字面量推导自己的签名。
  实际类型实参仍由整个对象推导，因此 `configured.label` 得以保留。显式类型实参优先，解析失败时保持未知。

[阶段测试](../../internal/compiler/pipeline/passes_test.go)检查这些路径在推导时直接读取的事实。

对于 `const run = options.run ?? (row => row.save())`，右侧回调从 `options.run` 的值类型获得签名。
这条依赖直接指向左操作数，避免回调依赖包含自身的合并结果。`||` 遵循相同规则。
如果整个表达式已有上下文，例如 `const run: Handler = ...`，两个分支都沿用外层契约。
即使契约暂时无法解析，也保留这个来源。`&&` 只把外层契约传到右侧。
这些规则约束回调形参，实际调用目标仍须通过[值流](#成员值流)证明。

嵌套调用也可以从外部接收类型约束。

```ts
interface Spec<T> { run: (item: T) => string }
function wrap<T>(fn: (item: T) => string): (item: T) => string { return fn }
const config: Spec<Row> = { run: wrap(row => row.save()) }
```

`row` 依赖箭头函数的期望签名，签名中的 `T` 依赖 `wrap` 调用的期望类型。
求解器按 `run` 从 `Spec<Row>` 取出 `(item: Row) => string`，匹配 `wrap` 返回函数的第一个形参，
得到该调用点的 `T = Row`。调用的实际返回值不参与这条推导。相同函数在另一个位置可以获得不同绑定。
若只有 `const f = wrap(row => row.save())`，没有外部证据，求解器不会根据 `save` 的拼写猜测 `Row`。

回调契约也可以引用另一个函数的签名。

```ts
interface Choice { name: string }
function choose<T extends Choice>(input: { choices: readonly T[] }) {}
function run(prompt: typeof choose) {}
run(input => input.choices.map(choice => choice.name))
```

checker 在 `run` 的声明环境中把 `typeof choose` 绑定到函数符号。此时只需知道引用的是哪个函数，
即使 `choose` 在另一个文件中稍后才编译，结果也与文件顺序无关。
`inference` 读取 `choose` 的第一个形参作为 `input` 的期望类型。数组回调拿到的元素类型仍是 `T`，
访问 `choice.name` 时才沿[泛型上界](#泛型上界与成员查找)找到 `Choice.name`。
`typeof choose` 只提供签名，调用边仍需实际调用的证据。

[声明摘要中的索引工厂](../frontend/typescript.md#声明环境)也能传递回调签名。例如 `select(source, "send").handle(x => x.save())` 中，
[适配器](../../internal/frontend/ecmascript/tsprogram/summary_input.go)将工厂结果关联到这次调用，类型实参以 `source` 为输入，回调的期望签名再读取该类型实参。
`x` 的类型来自所选方法的形参，不能用回调体里的 `save` 反推。

[阶段测试](../../internal/compiler/pipeline/passes_test.go)检查期望类型的输入与求解时机。
[跨文件用例](../../tests/semantics/typescript_context_test.go)覆盖同名遮蔽、类型别名、泛型接收者和未知槽位。

### 形参位置与剩余参数

回调的形参类型可能来自另一个声明的整组参数。以下例子中，`rows.map` 的接收者类型取决于 `run` 的第二个形参。

```ts
interface Job<T> { run(key: string, rows: readonly T[]): void }
type Forward<E extends Job<Row>> = (...args: Parameters<E["run"]>) => void
const inspect: Forward<Job<Row>> = (key, rows) => rows.map(row => row.save())
```

当前 TypeScript 编译单元通过 checker 查询 `rows.map`。
共享类型模型将形参表表示为固定位置和可选的剩余参数。

- 上例中 `E["run"]` 选出 `Job<Row>.run`，`Parameters` 保留两个位置，所以 `rows` 的类型是 `readonly Row[]`。
- `ParameterSuffix` 从给定位置取得余下的参数。`Parameters<F>` 从位置零开始，`(key, ...args)` 中的 `args` 从位置一开始，
  此时 `args[0]` 和上例的 `rows` 取自同一位置。

拼接或截取参数时，`TupleView` 保存原始类型和位置。工作队列只为实际使用的槽位登记依赖，
避免把求解过程中暂时未知的元素写入一个新的元组。迭代整个序列时才读取所有固定位置，数组尾部只需取一次元素类型。
循环引用、越界和未知来源不提供目标。查询接受 `TypeSteps` 预算约束。

见[SDK 成员投影测试](../../tests/semantics/checker_projection_test.go)和[跨文件回调用例](../../tests/semantics/typescript_context_test.go)。

### 成员选择与调用

名称绑定先处理不依赖接收者类型的引用，按文档把需要接收者的引用序号保存在 `MemberUses`。
在 Go 中，`pkg.F` 可能引用导入包的函数，`Box.Copy` 也可能是跨文件类型的方法表达式。
先检查已绑定的包身份，再决定走名称绑定或成员选择。Go 的 [签名提取](../../internal/frontend/golang/extract_signatures.go)
保留上游给出的顺序，[签名解析](../../internal/frontend/golang/signatures.go)在本轮材料中确定类型身份。

Go 在 `inference` 读取本轮 SDK 成员选择，缺失时推导接收者类型，再由 `members` 补足有依据的成员。
Python 在 `inference` 内先求出接收者类型，再按稳定的类型查找成员。
TS 和 TSX 由 checker 处理链式表达式，适配器将成员声明的位置映射为仓内目标。
读取属性、写入属性、调用方法各自过滤合法目标。
当语言只有构造器、参数注解或动态调用线索时，调用阶段仍由语言规则解释这些线索。

## 函数摘要

TS / TSX 提供函数体的声明序号和结构化控制流。Compiler 在构建控制流图时收集可达的返回表达式，
文档的到达定义求解成功后，将 [FunctionSummary](../../internal/ir/function_summary.go) 写到对应的声明节点。
[出口覆盖情况](../ir/README.md#函数返回摘要)与返回值的类型、调用目标分别判断。
表达式箭头函数有一个隐式返回。嵌套函数有独立控制流入口，异常退出没有返回值。
包含可达的不透明控制转移时，函数体不给出摘要。显式返回注解继续由 `signatures` 解析。

[返回回调的工厂](../../tests/cases/testdata/typescript/calls/factory-returns/)只有在每个正常出口都返回值且函数同步时，
才能用 `SynchronousReturns()` 追踪直接调用目标。分析可能发生的写入时，部分路径上的同步返回值也需要考虑。

调用者需要返回类型时，`inference` 按需读取摘要，
并在函数自己的作用域及控制流位置求解每个返回表达式。
返回分支的类型全部可知时，求解器汇总相同类型或形成联合类型，并为 async 函数保留一层 Promise。
例如分支分别返回 `Item` 和 `Promise<Item>` 时，async 函数的结果是 `Promise<Item>`。
循环调用中缺少返回证据时，结果保持未知。
由返回摘要得到的成员依赖仍使用原来的读取或调用关系。

### 返回值来源

```ts
function wrap(fn: () => void): { execute: () => void } {
  return { execute: fn }
}

const first = wrap(load)
const second = wrap(save)
first.execute()
```

`first.execute()` 只依赖 `load`。TS / TSX [分派](../../internal/compiler/analysis/modulecall/dispatch.go)沿调用结果回到唯一绑定的函数体。
遇到 `fn` 时只代入 `wrap(load)` 的实参，再回到调用方的环境继续追踪。另一处 `wrap(save)` 的输入不参与合并。
`callable_result` 证据指向产生该值的调用表达式。显式返回类型不替代实现证据。

所有正常返回路径都要提供函数值。分支、提前返回和 `finally` 的覆盖由共享控制流计算。
缺失返回值、未建模的控制转移、递归结果、异步函数和生成器不能提供这样的证明。
Go 的回调分派沿形参和稳定初始化值追踪，遇到工厂调用结果时保留缺口。
[阶段测试](../../internal/compiler/pipeline/parameter_dispatch_test.go)和[公共图测试](../../tests/semantics/returned_callable_test.go)
保留多调用点、嵌套转发、返回闭包和异常清理的预期。

### 回调返回类型

```ts
// api.ts
import type { Entry } from "./model"
export declare function list(): Entry[]

// use.ts
import { list } from "./api"
list().map(entry => entry.row).forEach(row => row.save())
```

假设 `Entry.row` 的类型是 `Row`。要定位 `Row.save`，求解器先从 `forEach` 的形参反向请求
`map` 的结果。`map` 需要知道回调的返回值，而 `entry.row` 又依赖 `entry` 的[期望类型](#上下文类型)。
TS / TSX 的 checker 从 `list()` 的 `Entry[]` 推导内联回调与具名回调的结果。
[阶段测试](../../internal/compiler/pipeline/array_callbacks_test.go)验证两处选择指向同一源码成员。
将 `project` 作为参数传给 `map` 不会产生直接调用它的边。

旧版推导规则中，[库签名](#库签名实例化)对 `map` 的回调结果增加一层数组。
flatMap 对每条联合类型分支展开一层数组，标量成为单个元素，再合并各分支。两者都不会隐式等待 Promise。
例如回调返回 `Row[][]` 时，`map` 得到 `Row[][][]`，`flatMap` 得到 `Row[][]`。
回调返回 `Promise<Row[]>` 时，两者都得到 `Promise<Row[]>[]`。

[流水线测试](../../internal/compiler/pipeline/array_callbacks_test.go)检查求解依赖和调用归属，
[跨文件测试](../../tests/semantics/typescript_arrays_test.go)核对 O1、O2 的结果和三层图证据。

## 固定点求解

符号之间的依赖可以成环。循环体的一次赋值会改变下一轮循环头的输入，两个文件也可能相互转导出。
一个 Pass 可以组织多个相互依赖的 Analysis。每当事实变化时，只重新处理读取过它的任务。所有相关任务都已读取最新输入时，分析达到固定点。
此时仍可能存在没有证据的目标。

[Worklist](../../internal/compiler/analysis/fixpoint/worklist.go) 负责按首次入队顺序调度、合并重复通知、检查取消和传递错误。
每次求解使用独立的队列。相同基本块、表达式或导出事实复用同一个任务，任务直接携带本轮状态。
控制流和导出链接有已知的传播方向。[表达式求解器](../../internal/compiler/analysis/inference/inference.go)在求值时发现依赖。
即使第一次读取的输入还没有类型，求解器也会登记读者。只有输入新增候选或证据增强时才重新调度读者。
已收敛的表达式直接复用缓存，仍然保留输入位置。

例如 Python 的 `alias = item` 和 `alias.save()`。如果 `item` 是带类型注解的参数，
求值从 `alias` 沿赋值回到参数。接收者类型收敛后，[成员查找](../../internal/compiler/analysis/inference/members.go)
才查询 `save`。引用和调用共享选择结果。查不到成员的已知接收者也可阻止同名猜测。
最后一次查找失败或取消时，本批次新求出的表达式和成员选择都不写入图。
[推导测试](../../internal/compiler/analysis/inference/inference_test.go)覆盖循环、重复读取、缓存和批次失败。

TS 和 TSX 的成员声明可以直接来自 SDK。提供方只返回类型时，适配器用该类型查找成员，
无需将接收者放进表达式工作队列。Go 的方法集和嵌入关系由 Go 适配器处理。

| 分析 | 任务及初始来源 | 再次调度的条件 | 预算 |
|---|---|---|---|
| [前向数据流](../../internal/compiler/analysis/flow/dataflow.go) | 从各执行入口出发的基本块 | 后继块首次可达，或合并后入口状态改变 | FlowSteps |
| [表达式推导](../../internal/compiler/analysis/inference/inference.go) | 适配器请求的表达式及其操作数 | 新类型或增强的证据唤醒已登记的读者 | TypeSteps |
| [导出链接](../../internal/compiler/analysis/binding/exports.go) | 从导出项和声明开始，沿转导出规则传播 | 首次发现某个目标或证据增强 | Evidence 按规则和不同的事实计数 |

一个任务等待执行时可以收到多次通知。它执行时直接读取最新状态，所以只需排队一次。
执行前先移除待处理标记，这样即使一个基本块的后继是它自己，回边带来的变化也能触发下一轮。
导出表的候选顺序取决于事实的首次发现顺序，证据增强只更新原位置。

例如 Python 的局部变量存在多条到达写入时，求值规则登记所有右值，任一输入变化都能重新唤醒读者。
[分层评测](../verifier/corpus.md#依赖覆盖)分别衡量能否找到依赖、识别调用和提供完整证据。

每种分析都需要说明变化如何收敛。例如转导出的目标来自有限的声明，每份证据只能向更高的置信度移动。
调度器在队列清空时再检查一次取消。分析成功后才能将结果交给后续 Pass，失败时丢弃本次求解的临时状态。
[调度测试](../../internal/compiler/analysis/fixpoint/worklist_test.go)覆盖队列顺序、循环回边和失败中止。

### 数据流求解

[共享求解器](../../internal/compiler/analysis/flow/dataflow.go)沿 CFG 向前传播。每个执行入口从空环境开始，其余基本块初始不可达。
不可达的前驱不参与合并。已经到达但没有类型证据的路径会使汇合处失去该证据。

[求解顺序](../../internal/compiler/analysis/flow/order.go)由控制流边决定。例如两个循环之间有一段顺序代码，
第一个循环内的赋值可能多次改变循环头的输入。先在循环内求到固定点，中间代码只需处理一次合并后的输入，
第二个循环也能从稳定的定义集合开始。

1. 目标编号都大于源编号时，块的存储顺序就是拓扑序。直接顺序访问，无需工作队列。
2. 自环和指向较小编号的边圈定一个连续区间。区间前后的块仍按编号访问。若沿每个块的第一条后继边
   恰好按编号走完一圈，区间是单个强连通分量（SCC），块序已经是逆后序（RPO）。
3. 其余情况把区间内的边按 CFG 后继顺序投影到临时 CSR，调用 GoGraph 的 `TarjanSCCCtx`。
   分量按拓扑序求解。跨分量的边仍然合并输入，目标块等前驱分量收敛后才执行。
   投影中孤立的块仍可能连接前缀或后缀，需要单独访问。
4. 分量内按 DFS 完成时间的逆序首次入队。例如循环内的两个分支在回边前汇合，RPO 让两条分支先于汇合块执行，
   即使汇合块的编号更小。输入再次变化时仍由 FIFO 队列调度，直到分量收敛。

若存在多块分量，在 CSR 末尾加一个临时根，按 Tarjan 返回的顺序从汇到源连接各分量的 DFS 根
（当前 GoGraph 实现中每组最后弹出的块）。调用一次 `ReversePostorderCtx` 即可得到所有分量的内部顺序。
DFS 进入某个分量时，所有跨分量的后继都已访问过，因此该分量的块连续完成。
去掉临时根后，按拓扑序和各分量大小切分 RPO 即可。临时根不参与求解，也不进入 Semantic Graph。

边上的类型守卫和基本块中的读写始终从原始 CFG 读取。分量和局部编号只用于本次求解，
最终按原块编号重放各读取位置的事实。

只读路径共享同一份状态。若两个分支都没有写入，汇合时可以直接复用它。写入、屏障、类型守卫和不同状态的合并
需要独立的可写状态。固定点后的重放也遵守这个约束，避免一个分支的局部写入改变另一个分支的读取结果。
每次访问可达块和后继边都计入 `FlowSteps`，复制和合并另按处理的表项计费。

| Pass | 基本块内的变化 | 到达同一位置的多条路径如何合并 |
|---|---|---|
| Reaching Definitions | 写入替换旧定义，删除置为未绑定 | 取定义位置的并集，保留任何一条路径上的未绑定可能 |
| Flow Conditions | 分支边引入带方向的谓词，写入使相关条件失效 | 取共同谓词的交集，类对象取较弱的证据精度 |

```python
f = a
while ready:
    f()
    f = b
```

首次进入循环时 `f()` 读取 `a`。回边把 `f = b` 送回循环头，下一次分析得到 `{a, b}`。
即使循环体末尾仍然只有 `f = b`，本次读取的结果也必须更新。
分量内的基本块首次可达或入口状态改变时，求解器将它加入当前分量的队列。可达定义来自有限个源码位置，
类型证据在合并时只能减弱或消失。所有分量收敛后，各 Pass 按稳定的块入口状态重放有序读写，
只为最终结果记录证据。取消或耗尽预算时整轮编译失败。

[结构化控制流](#结构化控制流)保留各语言的求值顺序。Python 的 `for` 只在取到元素时写入目标，正常耗尽进入 `else`，`break` 绕过它。
TS / TSX 的 `for` 在 `continue` 后仍执行更新表达式，`do … while` 先执行循环体再检查条件。
建图时按嵌套层次分别确定 `break` 和 `continue` 的目标。
`with` 等尚未展开内部控制流的语句可能隐藏循环跳转。此时保留跳出、继续迭代和顺序执行三种可能，避免误用正常出口上的类型证明。
[固定点测试](../../internal/compiler/analysis/flow/reaching_test.go)、[Python 用例](../../tests/semantics/python_reaching_test.go)
和 [TS / TSX 用例](../../tests/semantics/typescript_flow_test.go)分别检查中间证据与最终调用目标。

## 依赖发现与细化

一个名称指向谁、它如何使用这个目标、证据有多强，可以分别回答。[使用与绑定模型](../ir/README.md#使用位置与候选证据)分别记录目标、角色和证据。

显式继承与实现子句在建立类型层次时就需要目标。[BindHeritage](../../internal/compiler/analysis/dependency/heritage.go)
按源码顺序处理子句，适配器负责查找合法的基类或接口。共享逻辑用同一份候选证据记录 `Use` 和结构边，
供后续成员查找和方法契约推导使用。

调用解析开始前，[PrepareDiscovery](../../internal/compiler/analysis/dependency/prepare.go) 根据可见绑定和到达定义补齐显式子句的直接导入项，
同时保存调用与引用的来源及直接导入项的 `Ref`。调用分派结束后，流水线处理使用位置。

1. [Dependency Discovery](../../internal/compiler/analysis/dependency/discovery.go) 将引用、调用和资源的解析结果按源码位置组织为 `Use`。
   `UseSite` 记录原始语法形式、序号和所属声明。`Use.Direct` 单独记录直接绑定的源码项。
   每份目标证据形成一个 `UseBinding`，保存目标、依据、置信度和可选的证据位置。
   空候选集表示没有仓内目标。已确定的调用和读写角色随绑定保留，Go 类型用途按[文档规则和候选声明](pipeline.md#依赖发现的输入)补齐。
2. [Dependency Refinement](../../internal/compiler/analysis/dependency/refinement.go) 在已有绑定上补充隐式读取、调用目标的类型用途和词法捕获。
   [使用位置完整性](../ir/README.md#使用位置完整性)决定本轮是否要补齐角色，语言规则和共享 Pass 只补充缺少的角色。
   `x += y` 的 `x` 同时读写，内层函数还可能捕获它。
3. [`dependency.Finalize`](../../internal/compiler/analysis/dependency/finalize.go) 在 `O1`、`O2` 的流水线末尾执行一次。
   先为显式子句记录导航位置，按绑定目标引用已有的 `extends` 或 `implements` 边，避免凭 `RoleType` 再生成 `uses_type`。
   推导出的方法契约没有独立的源码使用位置。其余使用按绑定的角色登记直接依赖，按[分析计划](pipeline.md#分析目标与执行计划)保留导航记录。
   `Occurrence` 引用索引中对应的边，同一位置的多个角色可以各自保留证据。

例如 `item.save()` 可能既有接口方法目标，也有满足实参证据的实现候选。
每个候选独立携带置信度。`O1` 下只要其中一个目标跨文件，就保留整个使用位置的候选集参与细化。
[图后端](../backend/README.md#依赖与导航)读取这些结果，切换发布策略时无需重新生成依赖和导航记录。

## 设计依据

- LLVM 的 [CallBase](https://github.com/llvm/llvm-project/blob/44a61626ed05a85ef2aecd336a8144af2ace9335/llvm/include/llvm/IR/InstrTypes.h#L1409-L1425)
  分别提供调用操作数和可直接确定的函数。CodeGraph 还需保留源码中的词法绑定、候选及其独立证据，
  由[下游分析](pipeline.md#调用解析的证据)判断能否沿唯一目标传播。
- Clang 的 [emitCatchDispatchBlock](https://github.com/llvm/llvm-project/blob/44a61626ed05a85ef2aecd336a8144af2ace9335/clang/lib/CodeGen/CGException.cpp#L981-L1044)
  依次测试处理分支，[EmitBranchThroughCleanup](https://github.com/llvm/llvm-project/blob/44a61626ed05a85ef2aecd336a8144af2ace9335/clang/lib/CodeGen/CGCleanup.cpp#L1119-L1175)
  记录跳转穿过清理作用域后的目的地。CodeGraph 在建图时区分处理分支与清理路径。
- TypeScript 的 [bindTryStatement](https://github.com/microsoft/TypeScript/blob/936387e23bdb49cda89ab1bd81b8e04b2a7eb077/tsc/internal/binder/binder.go#L2043-L2119)
  从入口和写入收集异常前驱，检查器按 [ReduceLabel](https://github.com/microsoft/TypeScript/blob/936387e23bdb49cda89ab1bd81b8e04b2a7eb077/tsc/internal/checker/flow.go#L181-L219)
  选择对应出口的前驱。CodeGraph 使用前向数据流，按去向分开传播，在同一源码读取处汇合证据。
- CPython 的 [codegen_try_star_except](https://github.com/python/cpython/blob/3fc4d1f9b38e6a5fbb9daa5296d04e3247783af4/Python/codegen.c#L2650-L2858)
  将未处理的子组传给后续分支，暂存分支中抛出的异常，最后决定是否重新抛出。CodeGraph 只追踪这些路径的可达性和写入。

- CPython 的 [codegen_from_import](https://github.com/python/cpython/blob/3fc4d1f9b38e6a5fbb9daa5296d04e3247783af4/Python/codegen.c#L3040-L3056)
  按顺序写入导入项。[scan_block_for_locals](https://github.com/python/cpython/blob/3fc4d1f9b38e6a5fbb9daa5296d04e3247783af4/Python/flowgraph.c#L3212-L3262)
  沿控制流传播局部变量可能未初始化的状态。CodeGraph 还需要知道具体的写入来源，以便将使用位置关联到对应的导入项。
- *TypeScript Compiler Notes* 的 [Binder](https://github.com/microsoft/TypeScript-Compiler-Notes/blob/main/codebase/src/compiler/binder.md)
  解释了作用域容器、同名声明可以提供的含义以及单文件绑定的边界。CodeGraph 在单文件阶段区分类型和值，
  跨文件的可见性由本轮模块导出表确定。[Instanceof Narrowing](https://github.com/microsoft/TypeScript-Compiler-Notes/blob/main/codebase/src/compiler/checker-widening-narrowing.md#instanceof-narrowing)
  说明了运行时类检查如何影响分支内的类型。CodeGraph 目前只在证明匹配的路径上记录实例类型。
- *The Architecture of Open Source Applications* 的 [GHC](https://aosabook.org/en/v2/ghc.html) 章节以模块转导出说明名称和实体的区别。
  CodeGraph 保留标识符的词法绑定，用声明身份查询签名，另存函数值绑定。
  [LLVM](https://aosabook.org/en/v1/llvm.html) 章节说明 Pass 对分析结果的依赖。这里由分析目标选择工作范围，共享同步点和各适配器的编译计划确定执行顺序，阶段测试验证事实何时可用。
- Douglas Thain 的 *Introduction to Compilers and Language Design* 第二版 §7.5–7.6 在名称解析后沿符号链接检查表达式。
  CodeGraph 把链接保存在本轮语义图中，求值时可直接读取，单文件 Facts 可跨轮复用。
- *Essentials of Compilation* 图 8.5 先收集函数类型，再检查函数体。§8.4 和 §9.3 分别说明函数引用和名称遮蔽。
  CodeGraph 使用声明身份和定义位置区分同名实体，保留原始源码名称。[数据流求解](#数据流求解)参考 §6.2 图 6.5 的工作队列算法。
- [Go 编译器指南](https://go.dev/src/cmd/compile/README) 将类型检查和后续 IR 构建分开。
  [types2.Info](https://go.dev/src/cmd/compile/internal/types2/api.go) 分别记录名称使用、成员选择和表达式类型。
  CodeGraph 在同一轮图中分别索引这些事实，允许材料不完整时保留未知项。
- *Java Language Specification, Java SE 25* §6.5 根据上下文解释名称，§15.12.2.6 和 §15.12.4.4 区分调用类型与运行时方法定位。
  CodeGraph 将静态声明和分派候选分开记录。该区分适用于多种语言，具体重载与分派规则由适配器决定。

- MLIR 的 [DataFlowSolver](https://github.com/llvm/llvm-project/blob/44a61626ed05a85ef2aecd336a8144af2ace9335/mlir/include/mlir/Analysis/DataFlowFramework.h#L307-L318) 允许分析共享状态并按依赖调度。[SCCP](https://github.com/llvm/llvm-project/blob/44a61626ed05a85ef2aecd336a8144af2ace9335/mlir/lib/Transforms/SCCP.cpp#L120-L129) 将可执行路径分析和稀疏常量传播放在同一次求解中。CodeGraph 借鉴这一调度方式，用本轮 Semantic Graph 表达事实。
