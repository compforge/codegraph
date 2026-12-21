# Semantic Analysis · 绑定与推导

[编译流程](pass.md#编译顺序)规定事实何时可用。本篇解释这些事实如何得出，以及材料不足时能保留哪些结论。
从 [`item.save()`](compiler.md#追踪一次方法调用) 出发，可以沿一次调用所需的证据逐步查找。

| 问题 | 读取的事实 | 推导规则 |
|---|---|---|
| `item` 对应哪个局部绑定 | `Facts.Lexical` | [作用域与遮蔽](frontend.md#单文件作用域分析) |
| 哪些写入可能到达这里 | `Index.Reaching` | [到达定义](#到达定义)与[控制流](#控制流与类型收窄) |
| 此次读取的值来自哪些表达式 | `Graph.ValueSources` | [局部值流](#局部值流) |
| 此处每一条到达路径都能证明什么 | `Conditions` | [路径条件与类型收窄](#控制流与类型收窄) |
| `Factory` 从哪个文件导入，最终指向哪个声明 | `Index.Modules`、`Index.Exports`、`Index.BoundImports` | [模块导出表](#模块导出表)与[导入绑定](#从导入项到使用位置) |
| `await Factory.open()` 的结果是什么类型 | `Signatures`、`Values` | [表达式与类型](#表达式值类型与绑定) |
| `save` 的定义在哪里 | `Selections`、`Bindings`、`Calls` | [成员选择与调用](#成员选择与调用) |
| 表达式类型与成员选择相互依赖时如何收敛 | 各任务读取的事实及变化 | [固定点求解](#固定点求解) |

[共享索引](ir.md#共享索引)给出各类事实的身份与生命周期。分析规则只读取本轮材料与已有证据。
[依赖发现与细化](#依赖发现与细化)按使用位置汇集候选，分别判断每个目标的使用角色。

## 控制流与绑定

词法作用域确定名称归属。控制流分析进一步区分同一名称在不同路径上的取值。
到达定义和路径条件共用[前向数据流算法](#数据流求解)。到达定义为模块导出和名称绑定提供输入。
路径条件在 `guard operands` 绑定类对象和枚举成员后传播。两处测试可通过不同名称引用同一个类，
不同枚举成员也可以有相同的运行时值。见[联合类型的条件收窄](languages.md#联合类型的条件收窄)。

### 结构化控制流

在循环内遇到 `switch` 时，`break` 可以退出选择语句，`continue` 却要继续外层循环。
[语言适配器](languages.md#语言接入)按求值顺序记录[结构化控制流](../internal/ir/structured_flow.go)，
用读写位置、条件、循环体和各分支的贯穿规则表达源语言语义。
`control flow` Pass 通过[共享 Lowering](../internal/analysis/flow/lower.go)生成本轮[控制流图](../internal/ir/flow.go)（CFG）。
每个函数体都有独立入口。`FlowVariable` 同时记录名称和所属作用域，区分同一函数内的块级绑定。

| 结构 | 如何连接基本块 |
|---|---|
| 分支 | `Split` 把谓词和真假方向附到两条边上。短路时只在需要的路径计算右侧。`Join` 只合并仍可继续的路径。 |
| 循环 | 正常完成循环体和 `continue` 都经过更新步骤。回边连接到下一次测试或后测循环的入口。正常耗尽时可以执行 `else`，`break` 绕过它。 |
| 多路选择 | [分派](../internal/analysis/flow/switch.go)决定首先命中的入口，贯穿边从上一个分支末尾进入本分支。两种路径在执行分支体前汇合。 |
| 异常处理 | [异常边](#异常控制流)连接受保护代码和处理分支。离开区域前执行清理，保留各条路径原定的去向。 |
| 跳转 | 循环接管 `break` 和 `continue`，选择语句只接管 `break`。`return` 记录可达返回值，抛出异常的路径没有正常结果。 |

例如 `switch (item.kind)` 的 `case "a"` 和 `case "b"` 连续且共用一段代码时，一条边携带允许集合 `{"a", "b"}`。
若第一个分支执行了写入再贯穿到第二个，后者要合并直接命中和写入后的状态。贯穿时不能再次套用 `kind === "b"`。
未命中的边排除全部已列出的字面量，通向 `default` 或选择语句之后。计算型标签的求值可能改写原变量，
此时沿未命中路径依次计算标签，保留读写和跳转，放弃标签收窄。

建图和传播共用 `FlowSteps` 预算。条件求值的默认表达式若只读取名称，读取时的输入和两条路径的出口状态相同，
可以直接在当前块记录读取。若包含写入则保留分支。汇合时，来自同一份不可变定义列表的路径可以复用该列表，
仍需合并各路径的 `MayBeUnbound` 标记。
按需裁剪只作用于本次编译的 CFG。
[共享测试](../internal/analysis/flow/lower_test.go)覆盖贯穿策略、缓存事实复用、取消与预算耗尽。

### 异常控制流

假设函数先把变量 `f` 绑定到主实现，再在 `try` 中切换到备用实现。若切换前后都可能抛出异常，
处理分支中的 `f()` 就有两个候选。[共享建图算法](../internal/analysis/flow/exception.go)在进入保护区域和每次写入、
删除或失效后保留可能的异常路径。显式抛出直接进入异常路径。这样可以覆盖两次写入之间的失败，无需为每次读取增加异常边。

只有保护体抛出的异常才进入本组处理分支，正常完成保护体时才进入 `else`。
普通处理分支按源码顺序选择首个匹配项。未匹配的异常、处理分支或 `else` 抛出的异常都向外传播。
在 `except E as err` 中，筛选表达式先求值，匹配后写入别名，再通过 `FlowAssume` 记录实例条件。
[绑定与收窄](../tests/semantics/python_narrowing_test.go)仍需证明 `E` 唯一指向一个类。

处理异常组时，一个分支可以只处理一部分异常。建图时分开跟踪尚未命中、已经命中和处理时又抛出异常的路径。
第三类路径的写入仍能到达后面的处理分支，但最终必须向外传播异常。只有已经命中且没有待传播异常的路径可以正常离开。
由于不推断运行时子组的完整组成，命中后仍保留剩余异常向外传播的可能。

`finally` 中的读取汇合所有入口的事实。清理正常完成时，分别恢复原定的正常执行、返回、抛出、跳出或继续循环。
例如返回路径上的写入可以影响清理时的读取，不能影响 `try` 之后的普通语句。
若清理自身跳转，新跳转取代原去向。函数摘要只保留最终能离开函数的返回值，表达式仍在原返回位置求值。
嵌套清理中，相同的异常或跳转目标可以共用清理入口。展开和传播均计入 `FlowSteps`。
见[到达定义与嵌套清理测试](../internal/analysis/flow/exception_test.go)及[跨文件函数值测试](../tests/semantics/callable_values_test.go)。

### 到达定义

[Reaching Definitions](../internal/analysis/flow/reaching.go) 在 CFG 上向前传播每个名称可能来自的写入位置。写入产生一个新定义并替换旧定义，
删除使名称失去当前值。汇合处取可达前驱的并集，`return` 和 `raise` 结束的路径不参与后续汇合。

```python
def choose(flag):
    from first import run as f
    if flag:
        from second import run as f
        f()                     # second.run
    f()                         # first.run 或 second.run
```

`Index.Reaching[path].Uses` 按读取位置记录定义集合，`Exit` 按名称记录模块正常结束时的定义集合。
上例第一次调用只读到第二个导入项，第二次调用可以读到两个。若去掉第一次导入，`flag` 为假时 `f` 尚未赋值。
汇合结果用 `MayBeUnbound` 保留这一信息，名称解析不会据此认定 `second.run` 是确定目标。

跨块传播只需保留在某个基本块首次写入前就可能被读取或捕获的局部变量（upward-exposed uses）。
模块绑定还要供出口查询。收敛后按块重放全部访问，为只在块内使用的值也生成逐位置的定义集合。

`reaching definitions` 只需要文件内的位置和路径，因此可以先于 `exports` 运行。
`exports` 用模块出口选择可转发的名称，`names` 将每次读取关联到已链接的导入项或局部声明。
对于 `saved = f`，`callables` 读取赋值当时的 `f`，后面对 `f` 的重新赋值不会改变 `saved` 已经取得的函数。
见[阶段测试](../internal/pass/pipeline/reaching_test.go)和[调用与导出用例](../tests/semantics/python_reaching_test.go)。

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
`callables` 据此追踪函数候选，`inference` 在固定点求解中依赖每个右值的类型。
不同路径的类型可以合为联合类型。若存在未赋值路径、未知写入或尚无类型的来源，就不能只用已知分支发布结论。

局部存储通常只在同一函数体内追踪。[闭包捕获](#闭包捕获)可以把稳定的来源传给延迟执行的读取。
复制值保留复制时的来源，对象属性之后的变化由[成员值流](#成员值流)单独追踪。
值流是编译期证据，Backend 可以只发布调用者到目标方法的依赖。
见[局部值流用例](../tests/semantics/typescript_value_flow_test.go)。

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

直接赋值 `const alias = box` 使两个名字指向同一对象。`alias.row = second()` 会影响随后对 `box.row` 的读取。
如果之后把 `box` 绑定到新对象，`alias` 仍指向原来的对象。属性写入要追踪对象的来源，名称写入要追踪绑定的定义。

值的来源、静态类型和路径条件分别取证。例如 `const alias = box as any` 中，类型擦除保留对象身份。
`alias.row = next()` 可以影响 `box.row`，但仅凭这次复制不能把 `box` 的静态方法绑定给 `alias`。
同样，`as T` 只改变表达式的类型。断言函数正常返回后得到的[路径条件](#控制流与类型收窄)
只约束相应位置的读取，不改写对象的创建点或声明类型。

1. 适配器记录接收者的读取位置、成员写入位置和静态键。名称写入与成员写入共用 `WriteSources`。
2. `callables` 确定函数候选后，[`member flow`](../internal/analysis/flow/effects.go) 将已知形参写入映射到调用点，
   与直接写入一起建立[反向索引](../internal/ir/members.go)。例如 `function set(dst, value) { dst.row = value }`
   在 `set(box, next())` 处以第一个实参为接收者，以第二个实参为右值。两个实参都求值之后才写入。
   多个函数候选中仅部分可能写入时，受影响的键失去旧值依据。调用方和被调方保留独立的控制流。
3. [别名分析](../internal/analysis/flow/aliases.go)按局部复制关系分组，只索引有可达写入的组。
   [成员查询](../internal/analysis/flow/members.go)沿每条路径回查最近一次写入，按各次复制时的到达定义比较来源。
   能证明来源相同才覆盖，来源不同则跳过。可能存在别名但无法确定来源、动态键、删除和未知右值都会阻止沿用旧值。
   通过可能别名写入也会使已有的成员收窄条件失效。
4. 求解器读取所有可达右值。若部分路径保留初始值，也要合并该值，缺少任一来源时保留未知。
   反向查询消耗 `FlowSteps`，类型合并消耗 `TypeSteps`。预算耗尽时不能用已访问的路径发布部分结果。

一个对象上的同一个键可能有多个来源。例如 `{item: first, ...(flag ? {item: second} : {})}`
只创建一个对象。IR 的 `Selection.Parts` 分别保留每个可达字段的接收者和右值，
[成员查询](../internal/analysis/types/objects.go)从右向左查找。只在部分路径写入时先保留这些来源，
再为其余路径继续查找。遇到确定写入就停止，所有路径都无法确定的展开会阻断更早的来源。
仍有缺失路径时，读取结果包含 `undefined`，缺失路径不能提供调用目标或属性声明。
这与明确写入 `undefined` 不同，后者是一次确定的覆盖。见[阶段测试](../internal/pass/pipeline/passes_test.go)
及[跨文件用例](../tests/semantics/typescript_value_flow_test.go)。

[语言规则](languages.md#对象字面量)决定哪些接收者可以应用这些事实。
[语义用例](../tests/semantics/typescript_value_flow_test.go)覆盖分支、循环、异常清理、解构和展开。

### 闭包捕获

词法绑定回答闭包读的是哪份存储。要用这份存储推导调用目标，还要知道闭包执行时可能读到哪些值。

```ts
function schedule(flag: boolean) {
  let item = create()
  if (flag) item = restore()
  return () => item.save()
}
```

1. 语言适配器识别有明确创建位置的闭包。在外层创建处记录 `CaptureName`，以内部读取的源码位置关联独立函数体中的 `LoadName`。
2. 到达定义收敛后，[捕获分析](../internal/analysis/flow/captures.go)取得创建点上的两次候选写入，
   从创建点之后沿所有可达后继检查存储是否稳定。循环回边可能再次经过创建点之前的写入，提前返回的路径只需检查它自己的后继和清理逻辑。
3. 若创建点唯一、每条到达路径都有定义且之后没有可能的改写，内部读取复用这些定义。
   若创建后没有通过别名或已知调用写入成员，成员回查也从创建点开始。`callables` 和 `inference` 沿原有值流查询继续推导，两个函数体保留独立入口。

同一规则适用于形参注解中的类型查询。例如 `let x; x = load(); const visit = (v: NonNullable<typeof x>) => v.save()`，
分析器在回调边界记录 `x` 的捕获，查询点的类型依赖稳定的到达定义。若某条路径没有赋值，推导保留未知。
有显式类型或初始值的声明沿用声明类型。

如果在创建后执行 `item = other()`，或者其他闭包能改写 `item`，就不能据此确定 `save` 的目标。
[条件分析](../internal/analysis/flow/conditions.go)在创建处读取已收敛的外层条件，验证绑定稳定后，
与闭包内部到达同一读取的条件取合取。若接收者所在别名组有成员写入，放弃继承成员条件。
回调执行时机未知，提升的函数声明和存在多个创建点的读取都不能借用这些条件。检查后继消耗 `FlowSteps`。
见[语言规则](languages.md#局部值的来源)、[中间事实测试](../internal/analysis/flow/reaching_test.go)和[跨文件调用测试](../tests/semantics/typescript_value_flow_test.go)。

### 控制流与类型收窄

```python
from events import Message

def encode(x):
    if not isinstance(x, Message):
        return None
    return x.to_json()
```

[Python 适配器](../internal/language/adapters/python/narrowing.go) 将 `isinstance` 降为 `InstanceOf` 谓词。
上例在否定条件为真时返回。继续执行的边上，`x` 通过了实例测试。
[TS / TSX 适配器](../internal/language/adapters/ecmascript/flow.go) 对 `instanceof` 使用相同的谓词。
`guard operands` 依据名称绑定求出类对象。只有唯一的运行时类值才能支撑实例证明，纯类型导入不能提供这份证据。
对于没有其他接收者来源的值和显式 `unknown`，未被遮蔽的[标准库实例构造器](languages.md#标准库类型模型)
也能提供类对象。例如 `catch (e) { return e instanceof Error ? e.message : "" }` 中，
只有测试成立的分支可以使用标准库的 `Error.message`。有具体声明或可追踪赋值时，保留原有推导，
避免覆盖仓内子类的成员。见[内建类守卫测试](../tests/semantics/semantic_environment_test.go)。

TypeScript 的 `if (!isRow(x)) return` 在继续执行的路径上也能提供类型。
控制流先保留各个实参的读写。待 `callables` 确定唯一声明，`guard operands` 才能根据
`value is Row` 中的形参位置找到调用方的 `x`。断言类型在函数声明处解释，与数组筛选共用同一份签名。
数组层和联合类型随断言保留。谓词可能检查任意属性，经过别名改写成员也会使这项证明失效。

独立调用的正常返回边也可以携带条件。前端用 `ReturnGuard` 记录调用位置和实参序号。
`guard operands` 只保留唯一声明的断言签名指定的实参。类型断言提供目标类型，条件断言复用实参的测试，
两者都不重复求值。异常或绕过调用的路径不继承这条边的条件。
若局部值有独立的赋值来源，先求出来源类型，再用断言细化未知值或动态值，避免丢失对象字面量和工厂结果的字段。
见[分阶段用例](../internal/pass/pipeline/narrowing_test.go)和[支持范围](languages.md#联合类型的条件收窄)。

[Flow Conditions](../internal/analysis/flow/conditions.go) 按词法绑定传播带真假方向的谓词。
汇合后只保留每条可达路径都能支持的条件。不同位置的实例测试按绑定后的类身份比较，保留较弱的证据精度。

条件别名把测试与使用分开。例如 `const hasId = "id" in item` 只保存测试，直到 `if (hasId)` 才在两条边上
分别推导属性存在或缺失。求解器沿别名链合成真假方向，每一步消耗 `FlowSteps`，不重复执行初始化表达式。
每条到达路径都必须保留同一次写入的测试。重绑被测变量、经别名改写相关成员或遇到控制流屏障都会使测试失效。
求解器只索引确实用作条件的别名，按被测变量查找需要失效的测试。见[语言规则](languages.md#联合类型的条件收窄)。

严格比较也能约束绑定本身。若 `key` 的类型是 `string | true`，则 `key === true ? fallback : key`
的假分支可以排除字面量 `true`，用剩下的字符串查表。对于 `string | boolean`，假分支仍可能是 `false`。
真分支按匹配字面量的运行时类别收窄。宽松比较涉及隐式转换，不能沿用这条规则。

同一词法绑定、接收者路径和成员上的正向字面量匹配可以合并。例如 `x.kind === "a" || x.kind === "b"`
的真分支允许 `"a"` 或 `"b"`。汇合时取允许值的并集，后续继续测试同一成员时取交集。
否定条件只保留各路径共同排除的值。有一条路径缺少约束时，无法据此排除其他类型。
集合运算消耗 `FlowSteps`，重复汇合没有增加允许值时不触发重算。
短路求值只在实际经过测试的路径上引入条件。重新赋值或删除使该绑定的条件失效。
成员写入按[已知写入位置](../internal/analysis/flow/conditions.go)检查同一接收者及其可能的别名。
例如检查 `pair.current.kind` 后，写入 `pair.other` 可以保留条件，替换 `pair.current` 则使其失效。
直接写入的字段名命中路径中的任一段时都清除对应条件，以覆盖对象引用自身的情况。
动态键或没有明确写入位置的嵌套赋值清除该组的全部成员条件，保留根绑定本身的条件。
收敛后，`Graph.Conditions` 按读取位置记录该处成立的条件。空集合表示没有共同证明，不能据此断定路径不可达。

[类型系统](../internal/analysis/types/narrowing.go) 分两步消费这些条件。

1. `type narrowing` 从肯定的实例测试或显式类型谓词得出接收者类型，按位置写入 `Graph.Narrowed`。
   上例中 `inference` 据此选择 `Message.to_json`，`references` 和 `calls` 共用这次选择。
2. 成员条件需要等到 `inference` 求出联合类型，再[在读取处筛选候选](../internal/language/module/narrowing.go)。
   例如 `if (x.current.ok)` 的测试本身仍读取全部候选。若两个分支的 `ok` 分别为字面量 `true` 和 `false`，
   真边上的 `x.current` 只保留前者。`x.other` 和声明类型都不受影响。
   同一步也处理字面量比较和[属性存在性测试](languages.md#联合类型的条件收窄)。

[判别字段的取值范围](../internal/language/module/narrowing.go)从当前分支实例化后的成员类型推导。
例如 `Tag<K>` 声明 `kind: K`，`Tag<"a" | "b">` 的 `kind` 允许两个值。排除 `"a"` 后，`"b"` 仍可能成立。
字段、别名和显式实参共用[类型替换](#泛型实例化)。只有每个候选值都已确定，才能用比较结果排除这个分支。
为避免把求解中的部分结果当成完整集合，取值范围只读取本轮不可变的类型注解和显式实参。
尚需推导的实参、循环别名或含空值的类型都保留其分支。

路径传播消耗 `FlowSteps`，类型筛选消耗 `TypeSteps`。条件只保留有限的共同事实，复杂析取在汇合后可能丢失精度。
条件分析从[含有守卫的执行入口](../internal/ir/flow.go)开始。一个函数内的无条件路径仍参与汇合，
同一文件里没有守卫的其他函数可以跳过。到达定义等分析仍可访问全部入口。

#### 运行时类型检查

```ts
function schedule(result: number | { rows: Row[] }) {
  if (typeof result === "number") return
  return () => result.rows.map(row => row.save())
}
```

1. 适配器将检查翻译成 `RuntimeCheck`。条件成立时只允许数字，继续执行的分支排除数字。
2. 控制流对同一绑定、同一访问路径上的允许集合做运算。连续测试取交集，可达路径汇合取并集。
   汇合后若允许所有类别，移除约束。条件计算无需等待 `result` 的类型。
3. [闭包捕获](#闭包捕获)证明 `result` 保持稳定，内部读取继承排除数字的条件。
   [类型推导](../internal/analysis/types/composition.go)在该处筛选联合分支，保留原来的对象类型和类型实参。
   于是 `row` 获得 `Row`，调用可以指向仓内的 `Row.save`。声明处仍保留完整联合类型。

只检查最外层类别。若一个声明可能属于多个类别，只要仍有交集就保留。
当允许集合为空，读取结果为 `never`。对 `unknown` 只能从单一类别恢复基本类型或数组形状，
不能据此选择具体的仓内声明。见[跨文件用例](../tests/semantics/typescript_flow_test.go)。

#### 空值收窄

```ts
const result = flag ? { item: row } : {}
const saved = result.item
if (!saved) return
saved.save()
```

[属性拓宽](#缺失属性与类型拓宽)得到 `Row | undefined`。在求出这个类型之前，控制流已经知道
能到达调用的路径都通过了 `saved` 的真值测试。[路径条件](../internal/analysis/flow/conditions.go)
用 `RuntimeKinds` 区分 `null`、`undefined` 和非空值。连续测试取交集，
多条可达路径汇合取并集。即使两个分支分别用真值测试和 `!== undefined`，汇合后仍可排除 `undefined`。

[类型收窄](../internal/analysis/types/narrowing.go)在读取处消费这份事实，只筛选最外层的值。
`saved` 在声明处仍有两种可能，调用处的接收者只剩 `Row`。数组本身非空不能证明每个元素都非空。
对可选链，先按控制流筛选当前值，再应用该次访问的非空条件，防止在已知为 `undefined` 的路径上生成调用。
[阶段用例](../internal/pass/pipeline/narrowing_test.go)分别验证条件事实、声明类型和调用前的接收者类型。
[阶段测试](../internal/pass/pipeline/narrowing_test.go)验证绑定、条件、实例和成员选择的先后关系，
[路径测试](../internal/analysis/flow/conditions_test.go)验证写入失效和预算边界。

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

`module targets` 先找到 `bridge.ts` 和 `impl.tsx`。[ECMAScript](../internal/language/adapters/ecmascript/exports.go)
在 `exports` 登记公开名 `load` 的源码位置，以及它从 `impl.tsx` 转发 `fetchItem` 的规则。
[Python](../internal/language/adapters/python/exports.go) 按正常出口的定义筛选模块直接成员和模块级导入绑定。
两种适配器都用 `ImportSite` 指定转导出的来源项，声明归属始终留在定义处。

每个适配器在定义处标记声明可以出现在哪些位置。例如 TypeScript 的 interface 只用于类型位置，
class 同时提供类型和值。Python 的模块变量既能被读取，也能出现在注解里。
转导出保留定义语言给出的分类，`export type` 进一步限制该路径上可用于求值的目标。

[link exports](../internal/analysis/binding/exports.go) 对每个公开名称保留几种查询结果。以 `bridge.ts` 的 `load` 为例，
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
[声明环境](languages.md#声明环境) 可以据此提供类型信息，无需为外部目标创建仓内声明或依赖。
无法枚举名称的星号导出只标记模块的导出集合不完整，不能证明某个具体名称来自外部。
规则和新增证明受 Evidence 预算约束，取消或超限时不安装部分导出表。
[编译阶段测试](../internal/pass/pipeline/passes_test.go)检查导入绑定开始前的表内容，
[链接测试](../internal/analysis/binding/exports_test.go)覆盖循环、重复路径、证据增强和失败边界。

## 从导入项到使用位置

单文件作用域分析用 `ImportSite` 记录导入语句和语句内的项序号。即使两个局部名称相同，
或者多个名称共享一段语句范围，每个绑定仍能指回自己的源码项。单文件 Facts 不保存跨文件目标。

Python 按源码顺序处理同一条导入语句中的各项。以 `from lib import run as x, other as x` 为例，
符号表保留两个绑定。控制流记录两次写入，第二次覆盖第一次。
[exports](../internal/language/adapters/python/exports.go) 读取模块出口的定义，
因此本地调用与下游模块经 `x` 访问的都是 `other`。即使暂时找不到 `other`，也不会回退到 `run`。
完整图仍保留两个 Import 节点与各自的来源，见[导入绑定测试](../tests/semantics/python_import_bindings_test.go)。

同名导入分散在多条语句时，需要区分使用位置和模块出口。

```python
from first import run as x
x()                         # first.run
from second import run as x
x()                         # second.run
```

`Index.VisibleBindings` 用[到达定义](#到达定义)从词法候选中选择生效的导入项。下游的 `from bridge import x` 读取模块出口，
因此只转发第二项。若两次导入之间定义了一个函数，函数体可能稍后才执行，不能仅凭定义位置推断它读取第一项。
对于 `with`、`match` 等缺少完整控制流边的区域，Python 适配器将其标为 `InvalidateWrites`，并用 `UnknownWrites` 记录其中可能改写的名称。
Flow Conditions 在此清空路径条件。到达定义只对可能改写的名称放弃原有结论，因此无关的循环不会让已被覆盖的导入重新生效。

[imports](../internal/language/module/bindings.go) 在本轮 `Index.BoundImports` 中按源码项保存绑定。
在[模块导出表](#模块导出表)的例子中，`app.js` 的导入项同时保留供导航使用的 `bridge.ts` 转导出项和可调用的 `impl.tsx` 声明。
命名空间导入保留目标模块，在看到具体成员名时查询其导出表。纯类型导入不提供运行时的值。

引用、继承和调用先在使用位置查找可见绑定，再按该项读取所需的目标。假如 Python 文件顶层写了
`from first import run`，函数内又写了 `from second import run`，该函数内的 `run()`
只使用后一个导入项。局部参数遮蔽导入时也不会回退到外层同名声明。
[作用域回归用例](../tests/semantics/import_identity_test.go)检查这些跨文件目标。

Symbol 层直接表达 `run ─calls→ fetchItem`。导入和转导出链解释目标的来源，
调用者查询无需经过这些源码项。发布范围见[实体选择](admission.md#发布实体选择)。

## 表达式、值、类型与绑定

名称绑定、成员选择、签名和表达式值分别索引，字段与身份见 [IR](ir.md#表达式值类型与绑定)。

提取阶段的 [ValueFlow](../internal/ir/expressions.go) 只描述单文件内的表达式操作与注解。
求值规则沿词法绑定、导入和类型层次推导候选。值之间的依赖只表达类型计算读过哪些输入，
不能证明运行时对象流向，也不会自动生成公共依赖边。

[Inference](../internal/analysis/inference/inference.go) 按需求解声明签名所需的类型别名、候选接收者和调用注解可达的表达式。
当输入增加候选或证据变强时，工作队列重新计算读取该事实的表达式或成员选择，直到收敛。
无独立依据的环得到空候选集。`Lookup` 区分已求值但无证据和从未求值。
每次求解在收敛后才写入结果，预算失败或取消会终止本轮编译。
`Analysis.TypeSteps` 为表达式和成员分析的每次任务执行及每个产出候选计费，`Analysis.FlowSteps` 单独限制 CFG 上的传播工作。`BuildReport.Analysis` 分别记录实际消耗。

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
见[分阶段用例](../internal/pass/pipeline/narrowing_test.go)与[类型归约用例](../internal/analysis/types/reduction_test.go)。

### 复合类型与候选集合

`TypeSet` 记录一次求值发现的候选。`Type` 表示其中一个类型，可以带有联合或交叉结构。
例如 `A | B` 是一个接收者。将它拆成两个独立候选会丢失“所有分支都必须支持本次操作”这一前提，
也会让某一分支先收敛时产生的成员边难以撤回。

1. 语言前端用 `Composition[ValueExpr]` 保留操作符和书写位置。绑定后得到
   `Composition[Type]`，每个组成类型独立保留声明、泛型应用位置和成员过滤条件。
2. 成员查找按原结构保存各分支的 `Selection`，分支访问和候选均计入 `TypeSteps`。
   求解器只调度有依赖的事实，整个接收者及其成员选择一起提交。
3. 语言规则按操作组合查找结果。继续求值需要每条路径的类型信息，投影到 Symbol Graph 时按目标声明去重。
   复合类型自身不增加公共节点。详见 [TypeScript 成员规则](languages.md#联合与交叉类型)。

[Go](../internal/language/adapters/golang/expressions.go) 对调用结果、成员、下标和 range 等需要传播的接收者求值。
[模块语言](../internal/language/module/expressions.go) 读取 TS / TSX 的表达式操作、Python 参数注解和运行时类型测试的类操作数。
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

#### 缺失属性与类型拓宽

```ts
const result = flag ? { item: row } : {}
const saved = result.item
saved?.save()
```

假设 `row` 来自另一份文件中的 `Row`。两个对象字面量在同一个表达式中参与推导，
第二个对象确定缺少 `item`。求解器在读取属性时才做 Object Literal Widening，
将缺失分支计入值的类型 `Row | undefined`，同时只为第一个对象中的真实键建立读取关系。
这样可以沿用原有成员查找的预算，无需枚举所有分支的键或生成占位声明。

- 条件表达式、数组元素和未注解的返回值可以形成共同的推导上下文。嵌套对象按同名属性继续配对。
  已经绑定的值在控制流汇合时保留各自的类型。显式联合类型仍要求每个分支都支持该操作。
- 一侧是有完整属性表的声明类型时，另一侧直接写出的对象可以省略可选键。
  [兼容性检查](../internal/analysis/types/relations.go)要求覆盖必选键，逐一验证给定字段。
  标量按值类型检查。对空数组，声明中的数组层已经足够，类型别名也可在求值后提供这一层。
  某个字段尚未求出时，查找等待对应事实更新。未知来源、计算键和不确定的展开不能证明缺失。
- 例如 `const page = ok ? read() : {entries: []}`，当返回类型有 `entries: Entry[]` 和 `row?: Row` 时，
  即使 `Entry` 来自未提供的依赖，也能沿 `page.row?.save()` 找到仓内的 `Row.save`。
  这个证明只用于判断当前分支是否能省略 `row`，不提供 `entries[0]` 的元素类型。
  对 `{row: Row} | {row?: undefined}`，第二支提供了明确的缺失值，读取后仍要根据使用位置排除空值。
  见[跨文件可选成员用例](../tests/semantics/typescript_objects_test.go)。
- `saved` 的类型保留缺失分支。`?.` 只在当前接收者上排除空值，因此 `result.item?.save()` 可以指向
  `Row.save`，而 `result?.item.save()` 缺少同样的证据。普通写入和方法分派仍需检查所有分支。

在数组元素或表达式返回值合并时，若新写出的对象和已有匿名类型具有完全相同的必选标量字段，
可以将这些候选归约到首个等价类型。例如 `value ?? { size: 0 }` 中，若 `value` 的非空类型为 `{ size: number }`，
读取 `size` 时就沿用原声明。只比较语法事实已经确定的 `string` 和 `number`，不会为比较而求解未读取的属性。
可选键、字面量类型、展开源或不同字段都会阻止归约。同一表达式里全部直接写出的对象、显式联合和控制流汇合保留各自的来源。

当条件表达式的一侧经类型谓词收窄为具名接口，另一侧是新写出的对象时，可以复用接口属性的声明。
例如 `isEntry(x) ? x : {size: 0}`，若接口要求 `size: number` 且只多出可选字段，后续读取 `size` 指向接口。
[归约规则](../internal/language/module/returns.go)要求接口属性集合完整，对象提供全部必选键且没有额外键。
它只使用已经确定的标量、条件分支和路径事实来核对值，目标为 `unknown` 的字段接受任意值。
展开、缺少必选键、值类型不兼容或证据不足时保留各自的来源。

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
[两处源码证据](../tests/semantics/typescript_objects_test.go)分别指向接口属性和字面量键。
键有源码贡献和词法父节点，不会因此成为外围函数或模块的成员。
例如 `{ item: row }` 中，属性声明和声明边覆盖 `item: row`，导航位置只覆盖 `item`。
简写 `{ row }` 的两个范围重合。

[跨文件用例](../tests/semantics/typescript_objects_test.go)覆盖返回值、展开顺序、嵌套泛型和调用证据。

### 索引签名

分析 `table[key].save()` 时，先根据 `key` 的类型选择适用的索引签名，再用签名中的值类型确定 `save` 的接收者。
例如 `type Table<T> = Record<string, T>` 在定义处保留值类型 `T`，只有读取 `Table<Row>` 时才代入 `Row`。

- [成员查找](../internal/language/module/members.go)优先使用具名成员。确定没有对应声明时，才按名字查索引签名。
- [选择索引签名](../internal/analysis/types/indexes.go)要求唯一匹配。有限键集合允许读取其中的静态名字，动态键需要开放的键域。
  若下标是字面量联合，逐个查询后合并值类型。任何一个键没有结果，整个读取保持未知。
  直接写出的键集合在提取时记录。别名或泛型形参提供的键域在读取或枚举时按当前实例求值。
  枚举整个集合可以读取统一的值类型，多个候选或证据不完整时保持未知。
- [求值](../internal/language/module/indexes.go)回到签名定义处，应用接收者携带的替换环境。下标、类型位置的索引访问和泛型实参推导共享这条路径。
  键匹配与值读取消耗 `TypeSteps`。索引签名可以传递类型，不能凭空增加一个字段声明。
- 唯一匹配索引签名的属性读取按语言内建索引操作计入 `builtin`。它解释如何取得值，
  不证明运行时一定存在该键，也不为写入、调用或值上的后续操作提供目标。联合类型的每个分支都要有证据。

语言适配器可在 `LibraryType` 上声明开放索引 `LibraryIndex`，分别给出可接受的键类型和成功读取的结果类型。
例如字符串表可声明数字键返回字符串。结果也可以引用模型自身，从而支持连续读取。
[ECMAScript 适配器](../internal/language/adapters/ecmascript/collections.go)用后一种方式描述 JSON 值。
`value.items[0].id` 的每一次读取都有索引依据，仍无法证明键存在、`items` 是数组或 `id` 是字符串。
分析保留调用和写入的独立诊断。见[非递归索引用例](../internal/language/module/properties_test.go)。

`Dynamic` 独立描述运行时形状有待确定的模型。静态类型擦除 `ErasedValue` 仅保留唯一的动态模型。
普通未知值没有索引能力，带索引的字符串表也不自动获得动态模型的行为。
[运行时检查](#运行时类型检查)可在受保护的路径上进一步确定类型。
若对字段有[可达写入](#成员值流)，则根据写入来源求值。例如把仓内实例赋给 `value.item` 后，
`value.item.save()` 可以关联到实例方法。见[语义用例](../tests/semantics/semantic_environment_test.go)。

交叉类型要在合并各部分的查找结果时确定优先级。例如 `{state: "ready"} & Record<string, never>`
的 `state` 来自显式声明。把开放索引的值也交给交叉运算，会把 `"ready"` 归约为 `never`，
使 `Extract` 误以为这个分支也满足 `{state: "idle"}`。因此签名选择区分开放和有限键域。若别名或类型实参的键域尚未求出，查找会等待该输入，
避免提前把其余部分的结果发布为完整选择。
[合并成员](../internal/language/module/members.go)时，若同一交叉类型有具名成员或有限键匹配，
就移除只靠开放索引取得的候选。嵌套结果保留这一来源信息。联合类型的每个分支仍独立提供值类型。
见[判别字段回归测试](../tests/semantics/typescript_discriminants_test.go)。

当 `table` 是 `Record<string, Row>`，而 `key` 来自分析范围外的包时，仓内仍有一条独立的证据。
只要读取命中，唯一的开放字符串索引就约束了值的类型。[索引读取](../internal/language/module/indexes.go)
保留可空的 `Row` 候选，后续 `?.save()` 可以产生最高为 `constrained` 的依赖。键本身的类型仍然未知。

求解器首次读取键时可能尚无结果。仅凭空结果发布候选，会在键收敛为具名属性或不适用的类型后留下无法撤回的关系。
[声明环境](languages.md#声明环境)已给导入的值或类型提供模型时，求解器等待实际键类型和读取位置的条件。
只有缺少模型时才考虑未知键的候选。此时必须独立验证[包导入和成员来源](languages.md#索引签名)，并排除具名成员、多签名、有限键域和过滤过的容器。
[中间事实测试](../internal/pass/pipeline/arguments_test.go)检查索引结果仍依赖两个操作数，键和结果各自保留不确定性。

枚举 `Object.values({ ...table })` 时，完整浅拷贝可以沿唯一来源读取索引值类型。
每层沿用来源的泛型绑定并计入预算，遇到循环、筛选、额外属性或多个展开源就停止。
枚举证据只说明值的类型，无法证明副本存在某个键。
对 `Object.values(table ?? {})`，先分别求每个分支的元素类型，再合并。
直接写在分支上的空对象不贡献元素。别名、额外属性或未知展开源不能充当空对象。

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

1. [前端](../internal/language/adapters/ecmascript/values.go)保留数组字面量中每个元素的位置和展开标记，
   下标读取保留接收者与索引表达式。空数组有自己的类型事实 `EmptyArray`。稀疏数组缺少完整的元素证据。
2. [ArrayLiteral 和 Join](../internal/analysis/types/composition.go) 统一合并元素、条件分支和函数返回值。
   展开时先取一层[迭代元素](#迭代与位置投影)。`Item[]` 与 `[]` 合并得到 `Item[]`，不同的数组类型保留共同的数组层和元素的联合类型。
   全为空时仍得到空数组。非数组分支不能按空数组消去，未知分支会阻止推导。
3. [表达式求值](../internal/language/module/expressions.go)按需读取数组和索引。已知数组的 `forEach`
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
[求解器](../internal/language/module/expressions.go)为 `join`、`length` 等不依赖元素类型的成员单独读取 `ArrayReceiver`。
即便 `convert` 的返回值未知，`join` 也能返回字符串，
而 `rows.map(convert)[0]` 仍需独立的元素证据。仓内同名方法按自己的签名求值。见[数组接收者用例](../tests/semantics/semantic_environment_test.go)。

当数组本身流入别名、返回值或回调时，求解器先等待完整类型收敛。仍缺少元素类型时，
数组字面量和已选定的库签名可以独立证明数组。求解器把元素记为
`unknown`，唤醒依赖该值的读取。这个结果不能通过自身的使用反推出更具体的元素类型。
例如 `const ys = rows.map(convert)` 中，即便无法推导 `convert` 的返回值，
`ys.forEach((item, i) => rows[i].save())` 仍可使用数字索引 `i`，而 `item.save()` 缺少目标证据。
`any[]` 和 `object[]` 有明确的数组层，元素按 `unknown` 处理。未绑定的 `Missing[]` 仍缺少声明证据，
不能用它替代 `unknown[]`。单独的 `any` 或仓内同名方法也不能证明数组。

[类型运算测试](../internal/analysis/types/arrays_test.go)覆盖空数组与未知值的区别，
[依赖测试](../internal/analysis/inference/inference_test.go)覆盖重复读取和预算，
[端到端测试](../tests/semantics/typescript_arrays_test.go)验证跨文件调用和三层图的证据。

### 迭代与位置投影

迭代有两个独立的问题。**每轮产出什么**由来源类型与消费方式共同决定，**跨轮传递什么**由循环或回调的状态约束决定。
[共享 IR](../internal/ir/iteration.go) 把这两类事实与控制流分开。控制流决定哪些路径可达，类型分析只在使用点需要时求解元素或状态。
适配器识别语言协议与库签名，分析器不根据方法名推测接收者的行为。

[Yield](../internal/analysis/types/projection.go) 每次消费一层。来源是联合类型时，每条分支都必须支持请求的协议，结果再合并。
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
[语言适配器](../internal/language/adapters/ecmascript/collections.go)先确定 `entries()` 的接收者，
给出可迭代的 `[string, Item]`。Map 的两个类型实参可以直接复用为这个元组的两个槽位。
[共享类型运算](../internal/analysis/types/projection.go)在 `inference` 中按使用方式读取事实。

| 使用方式 | 读取的事实 |
|---|---|
| `for…of` 和数组展开 | 消费一层迭代，得到本例的整个元组。直接迭代元组时才需要合并所有槽位的类型。 |
| `for await…of` | 从异步来源或同步来源取一个元素，再解开元素上的 Promise 层。 |
| `const [, item]` | 空位占据位置 0。只求解位置 1 的 `TypeArgument`，在原声明环境应用泛型替换。 |
| `pair[1]` 与 `rows[i]` | 元组需要确定的位置，数组需要数字下标。仅有迭代证据时无法推出下标访问。 |

**收集迭代结果时，先确定是否保留位置。** [Collect](../internal/analysis/types/projection.go)
对普通迭代来源使用 `Yield` 推导数组元素。对元组则保留位置，推迟到消费某个槽位时才应用元素变换。

```ts
const [, rows] = await Promise.all([otherTask, loadRows()])
rows.flat().map(row => row.save())
```

若 `loadRows` 返回 `Promise<Row[][]>`，`Promise.all` 的库签名声明同步迭代并等待各项。
外层 `await` 去掉整个结果的 Promise 层，解构读取位置 1 时才对 `loadRows()` 的结果应用 `Awaited`。
即使 `otherTask` 未知，仍能证明 `rows` 为 `Row[][]`。`flat()` 展开一层得到 `Row[]`，
于是 `map` 的回调参数获得 `Row`，调用解析可以定位 `Row.save`。直接迭代整个元组才需要全部槽位。

库签名还可以给出收集后的元素类型。以 `Promise.allSettled` 为例，先等待当前槽位的值，
再将结果绑定到 `PromiseSettledResult<T>` 的 `T`。元组只在选中某个位置时应用这层替换，
普通迭代来源对元素类型应用一次。返回值外层的 Promise 与每个元素的状态保持独立。

[求解器测试](../internal/pass/pipeline/arguments_test.go)验证跳过的槽位未被读取。
每次投影计入 `TypeSteps`，合并全部槽位前先检查预算。所需槽位未知时停止当前推导。
内建签名只提供类型事实，[跨文件测试](../tests/semantics/typescript_iteration_test.go)验证
`Item.save` 的调用和对应的文件、目录依赖。

### 解构与剩余绑定

解构中的普通绑定只取一个值，剩余绑定收集当前层尚未取出的部分。两者共享同一个输入位置。
[语言适配器](../internal/language/adapters/ecmascript/values.go)确定被取出的键或位置，
`inference` 按使用点求解复制的属性或序列中的元素。
在 `let { item: row } = await load()` 中，`item` 的读取指向返回类型的属性声明。
`row` 名称位置同时承载初始化表达式与首次写入。`InitializerOnly` 限定这个表达式只通过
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
- **序列**。空位消耗一个位置。`BindingSuffix` 从位置 1 开始，
  使用 [TupleView](../internal/analysis/types/parameters.go) 保留元组的原槽位和替换环境。
  `items[0]` 只读取 `pair[1]`。普通同步迭代来源按产出类型形成数组。
  联合类型先逐分支取剩余部分，再合并，避免把跳过的元素混入结果。

[流水线测试](../internal/pass/pipeline/arguments_test.go)检查未消费的槽位，
[跨文件测试](../tests/semantics/typescript_iteration_test.go)验证复制时点、位置和声明证据。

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

[声明类型规则](../internal/language/module/declarations.go)沿用现有求解器和 `TypeSteps` 预算。
单文件事实只保留语法和绑定属性。补料时重新绑定并求解，缺乏独立依据的循环保持未知。
[阶段测试](../internal/pass/pipeline/passes_test.go)检查定义位置和求解依赖，
[跨文件测试](../tests/semantics/typescript_declarations_test.go)检查重命名、遮蔽和补料。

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

1. [适配器](../internal/language/adapters/ecmascript/receivers.go)从 `this` 向外找绑定点。
   箭头函数沿用外层绑定，普通函数建立新边界。这里的绑定点是 `show`，其接收者来自返回的对象。
2. [求解器](../internal/language/module/receivers.go)按绑定点缓存 `ReceiverType`。
   显式 `this` 形参优先，类成员区分实例与类值。上下文函数签名也可以提供 `this` 形参。
   对象方法读取对象的期望类型，这里得到 `View`。只有缺少上下文时才读取字面量本身。
   已有上下文但证据尚未就绪时，等待依赖变化，避免把临时推断的成员加入结果。
3. [成员查找](../internal/language/module/members.go)先查 `View` 的直接成员。
   确认缺失后，代入泛型实参并计算基类型，按 `Omit` 的键限制定位 `Fields.title`。
   选择结果保留原接收者 `View`。过滤后的基类型不产生 `View extends Fields` 关系。

当前支持未合并接口的单个、未遮蔽的 `Pick` 或 `Omit` 基类型。
循环依赖缺少独立证据时保持未知，成员查找沿用 `TypeSteps` 预算。
[阶段测试](../internal/pass/pipeline/passes_test.go)检查调用解析前的依赖，
[跨文件测试](../tests/semantics/projected_receivers_test.go)检查接收者边界与成员目标。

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
[下标回归用例](../tests/semantics/typescript_collections_test.go)也覆盖了字符串写入和闭包改写。

[表达式求值](../internal/language/module/expressions.go)与[上下文类型](#上下文类型)共用已有求解器。
[阶段测试](../internal/pass/pipeline/expression_typing_test.go)检查实际读取的操作数和元组槽位，
[跨文件测试](../tests/semantics/typescript_typing_test.go)核对 O1、O2 的调用目标与依赖证据。

### 成员可选性

同一个 `Box<T>` 的不同使用点可以要求不同的成员集合和可选性。
`MemberRules` 在实例化时同时保留两种信息。成员过滤逐层叠加，可选性由最外层显式修饰决定。
例如 `Required<Partial<Box<Row>>>` 中的 `item` 是必选成员，其声明仍在 `Box` 中，读取结果仍为 `Row`。

- [对象展开](../internal/analysis/types/objects.go)只允许必选成员确定覆盖先前的同名写入。可选成员可能缺失。如果它是唯一可能的来源，仍可将读取连到声明。若它可能覆盖先前的写入，来源保持未知。
- [分支收窄](../internal/analysis/types/narrowing.go)在每个联合分支上读取当前使用点的可选性。
  `"key" in x` 为假时，可选成员仍有可能。只有必选标签的完整字面量集合才可用来排除分支。
- [实例化](../internal/analysis/types/composition.go)与[类型判等](../internal/ir/values.go)保留这些差异，避免使用点之间相互影响。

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

1. 名称绑定用声明位置和槽位标识[类型形参](../internal/ir/values.go)。`Box`、`View` 和 `create` 可以使用同名形参，内层绑定优先。
2. 读取函数返回签名时，[调用点](../internal/language/module/instantiation.go)提供显式或推导出的类型实参，别名保留它自身的应用位置。
   `Box.current` 仍是同一份声明。成员查找沿 `T → U → V → Item` 逐层取实参，每一步都在实参书写处解释名称。
3. [Substitute](../internal/analysis/types/substitution.go) 按需读取 `TypeArgument` 事实，保留数组、Promise、成员限制和复合类型的结构。
   不同调用方共享声明，绑定环境参与结果判等。求解器按应用位置和槽位复用实参，沿用 `TypeSteps` 预算。
4. 只有能确定目标的路径才继续解析。缺少实参、无法解释的类型或无独立依据的递归可以保留部分知识。
   投影保留 `Box.current` 和 `Item.save` 等源码中的目标。实例化环境仅在本次编译中使用。

[Go 的字段选择](../internal/language/adapters/golang/expressions.go)也复用这套替换。
Go 前端已把显式实参提取为带词法绑定的结构类型，适配器可直接提供 `TypeReference.Operands`。
嵌套应用先在外层环境中解释实参，再按内层声明建立绑定。结构类型携带剩余绑定，直到读取字段或容器元素。
共享运算只处理形参身份、实参与替换。嵌入路径、可寻址性和指针方法集由 Go 适配器判断。

继承成员分两步解析。先按成员名找到声明，再沿[唯一的继承路径](../internal/ir/hierarchy.go)从声明所在的基类回到接收者。
例如 `Pair<T, U> extends Box<U>` 且 `Rows extends Pair<number, Item>`，读取 `Rows.current` 时，
`Box` 的第一个形参指向 `Pair` 的第二个形参，后者在 `Rows` 的基类子句中绑定为 `Item`。
多条路径即使指向同一声明，也可能提供不同实参。此时保留成员身份，停止依赖该路径的类型替换。
[跨层回归测试](../tests/semantics/typescript_discriminants_test.go)覆盖字段、方法返回值和判别条件。

[类型运算测试](../internal/analysis/types/substitution_test.go)覆盖延迟读取和预算，
[跨文件测试](../tests/semantics/typescript_instantiation_test.go)覆盖多个实例、遮蔽、回调及三层图的证据。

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

`Item` 的类型依赖 `load` 的返回值。`signatures` 可以在返回值尚未推导时保留
[类型表达式](../internal/ir/expressions.go)。`inference` 从 `item.save()` 的接收者开始，
按需读取 [TypeArgument](../internal/language/module/arguments.go) 并在定义环境下解释每个操作数。

| 运算 | 本例的输入和结果 |
|---|---|
| `typeof load` | 绑定到 `load` 的声明，保留函数身份。 |
| `ReturnType` | 优先读取签名。此处未写返回注解，求解器记录对 `load` 的 `FunctionResult` 依赖，最终得到 `Row[]`。 |
| `Awaited` | 逐层解开外部 Promise。本例直接保留 `Row[]`。 |
| `[number]` | 取得数组元素 `Row`。成员解析可以继续查找 `Row.save`。 |

对于 `Awaited<ReturnType<typeof api.client.load>>`，适配器把静态成员路径拆成
`typeof api`、`["client"]`、`["load"]`。若 `api` 是命名空间导入，先按导出名绑定
`api.client`。局部遮蔽和跨文件常量遵循值绑定规则。后续每一步都在上一步的类型上查找成员，
保留接收者的泛型实参。路径中断时保留未知，查询本身不会产生运行时调用。

表达式 `await load()` 也可以为后续成员访问提供接收者。返回 `Row | Promise<Row>` 时，
按分支分别保留普通值、解开 Promise，再合并为 `Row`。数组内部的 Promise 仍留在数组内。
若普通值分支声明了自定义 `then`，静态分析无法证明等待后的结果，停止沿该路径推导。

[共享求值器](../internal/analysis/types/evaluation.go)区分两种依赖。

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

[模块规则](../internal/language/module/evaluation.go)复用成员查找与函数签名。
查询方法类型会保留接收者的泛型绑定，查询形参会保留未知槽位。
类型求值不产生运行时的读取或调用证据。前例的跨文件调用来自 `item.save()`。

[阶段测试](../internal/pass/pipeline/evaluation_test.go)验证延迟读取和求解器输入，
[类型运算测试](../internal/analysis/types/evaluation_test.go)覆盖替换、循环和预算，
[跨文件测试](../tests/semantics/typescript_evaluation_test.go)验证调用目标和三层依赖。

### 条件类型求值

[条件表达式](../internal/analysis/types/conditional.go)在使用点随泛型实参求值。
适配器记录检查类型、目标类型、两个结果分支和是否分配到联合的各个成员。
求值器读取检查类型和目标类型，用[类型关系](../internal/analysis/types/relations.go)选择分支，只读取选中的结果。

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
[求值测试](../internal/analysis/types/conditional_test.go)检查未决分支的再次实例化、循环和共享输入。

### 类型归约

`never` 表示已证明没有值。`T | never` 得到 `T`，`T & never` 得到 `never`。
`never[]` 仍然可以是空数组。缺失事实没有这些归约规则。

[归约器](../internal/analysis/types/reduction.go)检查相互冲突的标量和必选判别字段。
例如 `{kind:"ok"} & {kind:"error"}` 的 `kind` 没有共同取值，整个交叉类型归约为 `never`。
可选字段或不完整的字面量集合无法提供这项证明。

分配条件类型时，`(A | B) & (C | D)` 逐因子组合，每轮先排除矛盾分支并去重。
比较和扩展共用 `TypeSteps` 预算。[预算测试](../internal/analysis/types/reduction_test.go)验证耗尽时返回限制错误，避免发布部分组合。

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
[跨文件测试](../tests/semantics/typescript_filtering_test.go)检查调用和原始依赖证据。

判断字段能否赋值时要检查其完整声明类型。`status: "ok" | "error"` 无法赋给 `status: "ok"`，
即使运行时比较可以把某个值收窄到 `"ok"`。只有完整的属性列表才能证明字段缺失。若目标字段可选，只有源字段确定存在时才比较字段类型。
库回调遇到无法解析的谓词时沿用[原元素类型](#库签名实例化)，已证明为 `never` 的谓词则没有可用元素。

当 `Meta` 继承其他接口时，`"items" in result` 和 `Extract<Result<T>, {items: number}>` 都需要知道
`Meta` 是否可能提供 `items`。前者检查属性是否存在，后者还要判断类型能否赋值。两者共用
[按需取得的属性列表](../internal/language/module/properties.go)。每个源码中的 `extends` 操作数
都要在当前快照绑定到唯一的基接口，且沿途的属性列表必须完整。菱形继承只访问一次共同祖先，
遇到环或缺失证据时保留不确定性。属性类型仍通过声明和泛型实参求值。

交叉类型归约只枚举可以直接取得的完整属性列表。查询继承属性时才遍历基接口，按声明、属性和基接口数量
扣减 `TypeSteps`。结果只在当前求解器中复用，[预算耗尽](../internal/language/module/properties_test.go)
时不缓存部分结果。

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

[上界求解](../internal/language/module/bounds.go)与表达式、成员选择共用 `inference` 的工作队列。
`U extends T` 让 `U` 的上界依赖 `T` 的上界。没有独立证据的循环保持未知。
[ApparentType](../internal/analysis/types/bounds.go) 保留具名应用的实参，遇到 `T[]` 先保留数组层，
取出元素后再按需读取 `T` 的上界。联合上界沿用成员访问处的路径条件。
上界查找计入 `TypeSteps`，经上界推导的目标置信度最高为 `constrained`。

上界不填补缺失的调用实参，也不触发子类型兼容性检查。
[跨文件测试](../tests/semantics/type_bounds_test.go)覆盖成员、数组元素、分支收窄、遮蔽和三层图证据。

### 按需读取签名

签名是声明环境中的模板。以 `unwrap<T>(box: Box<T>): T` 为例，调用位置对同一声明有不同需求。
TypeScript 和 TSX 通过[签名查询](../internal/language/module/signatures.go)复用同一份模板。

| 消费者 | 需要的事实 | 可以停止的位置 |
|---|---|---|
| `unwrap<Row>(box).save()` | 声明的返回类型 `T` 和显式实参 `Row` | 实参已经给定，无需反推 `T` |
| `unwrap(box).save()`，其中 `box: Box<Row>` | 返回类型和从形参 `Box<T>` 提取的输入约束 | 直接读取 `Box` 的类型实参，无需展开字段 |
| `unwrap({item: row}).save()` | 输入约束和 `Box` 中从字段 `item` 到 `T` 的路径 | 只对需要结构匹配的具名类型提取字段约束 |
| `Parameters<typeof unwrap>` | 固定形参和剩余参数 | 无需读取函数结果 |

`signatures` 按声明登记签名。`O1` 由使用位置发起查询，`O2` 在此 Pass 中预先求出签名和声明约束。
下文描述的签名产物在两种计划中有相同的声明归属。输入约束优先，只有对应槽位缺少输入证据且调用有期望类型时，
推导才消费结果约束。调用点的具体类型实参始终留在各自的应用位置。

声明里的别名可以独立求值。某个形参的别名无法解析时，保留它的位置，其他形参仍可提供证据。
若 `typeof` 依赖正在推导的值，当前任务订阅该事实，保留重算机会。求解中的答案不能写入共享签名缓存，
约束仍在求解时，推导不能提前采用默认实参。[回归测试](../internal/pass/pipeline/demand_test.go)同时核对请求范围和最终调用目标。

### 泛型实参推导

```ts
function visit<T>(items: readonly T[], fn: (item: T) => void) {}
declare const rows: Row[]
visit(rows, row => row.save())
```

这里要解析 `row.save()`，需要先知道回调参数 `row` 的类型。`visit` 的调用边此时还没有生成。

1. `signatures` 在声明环境中把 `items: readonly T[]` 编译成[签名约束](../internal/ir/signatures.go)。
   要求解 `T`，读取第一个值实参并去掉一层数组。对于 `Box<T[]>`，先核对 `Box` 的声明身份，
   再读取它的第一个类型实参，最后去掉数组层。别名沿定义环境展开，重复的应用位置终止当前路径。
2. `inference` 通过[调用点](../internal/language/module/arguments.go)找到唯一的函数、方法或构造签名。
   需要回调的期望类型时，求解器读取该调用点的 `TypeArgument` 槽位。显式类型实参优先，
   即使无法解析也不会回退到值实参推导。
3. [InferArgument](../internal/analysis/types/arguments.go) 读取 `rows` 的类型 `Row[]`，得到 `T = Row`。
   同一槽位的约束必须全部满足且结果一致。缺失、未知或冲突时该槽位保持未知。
   约束构建和匹配消耗 `TypeSteps`，推导结果的置信度最高为 `constrained`。
4. 返回值、成员和回调复用相同的替换规则。求解器记录槽位对表达式的依赖，输入变化时重新求解。
   共享签名中的 `T` 始终保留。最终 `row.save()` 指向 `Row.save`，这条关系可以为文件和目录依赖提供证据。

构造签名的类型参数属于类。以 `class Box<T> { constructor(public value: T) {} }` 为例，
`signatures` 从构造器的第一个形参得到类参数 `T` 的约束。`new Box(row)` 和 `new Box(other)`
分别在各自的构造位置求解 `T`。读取实例字段或为构造器的回调提供上下文时，使用对应位置的替换环境。
构造调用的图目标仍是类，推导无需等待调用关系生成。

[标准库类型模型](languages.md#标准库类型模型)也可以直接声明构造约束。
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
- 对象字面量或其他声明的值可以通过 `PropertyConstraints` 提供证据。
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
   见[分阶段用例](../internal/pass/pipeline/arguments_test.go)。

当回调同时接收和返回同一类型参数时，反推可能形成循环。例如 `seed: T` 与 `update: (x: T) => T`。
求解器先按签名和已传入的实参位置选择证据。`seed` 独立提供 `T`，`update` 的参数可以消费这个结果。
即使 `seed` 尚未求出，也不会先用 `update` 的返回值填入槽位。缺少独立来源时才采用这类回调结果。
同级来源必须全部求出且一致，字段顺序和事实到达顺序都不影响选择。

某个槽位没有值实参约束时，求解器还可以将声明的返回类型与调用点的[期望类型](#上下文类型)匹配。
显式实参、值实参约束、期望结果的优先级由签名和调用语法决定。高优先级输入未就绪或互相冲突时，
保留未知，避免较早到达的低优先级事实污染求解结果。返回类型可以直接引用 `T`，也可以通过
`Box<T>` 的同名义类型实参或返回函数的参数和结果槽位提供证据。

[求解测试](../internal/analysis/types/arguments_test.go)覆盖冲突和预算，
[流水线测试](../internal/pass/pipeline/arguments_test.go)检查调用分类之前的事实，
[跨文件测试](../tests/semantics/type_arguments_test.go)检查 O1、O2 的目标与依赖证据。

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

1. 适配器按声明和位置记录 `ValueFlow.TypeDefaults`。[签名](../internal/ir/signatures.go)保持符号形式，
   直到某个位置需要默认值，求解器才用 `TypeDefault` 读取模板。类型中引用的名字在声明文件中绑定。
2. [调用点](../internal/language/module/arguments.go)区分省略和未知。显式类型实参列表只允许后续省略的位置使用默认值。
   没有显式列表时，先检查实际传入的值和期望结果提供的推导约束。任何被选中的来源仍在求解或存在冲突时，都保留未知。
   对于无法反推的输入形状，也要保留哪些实参可能影响该位置，防止提前采用默认值。
3. [DefaultArgument](../internal/analysis/types/substitution.go) 用已经确定的前序位置实例化模板。
   若 `U = Box<T>`，读取 `Box` 的成员时仍然只可见 `U` 之前的实参。自引用和向后引用都不能提供证据。
   模板读取与类型替换共用 `TypeSteps` 预算。

[类型系统测试](../internal/analysis/types/substitution_test.go)验证预算和替换环境的隔离，
[流水线测试](../internal/pass/pipeline/arguments_test.go)验证按需读取的依赖，
[跨文件用例](../tests/semantics/typescript_instantiation_test.go)验证调用、别名、继承与回调中的目标。

### 库签名实例化

若 `a` 与 `b` 分别为 `Map<string, Row>` 和 `ReadonlyMap<string, Other>`，
`(flag ? a : b).get(key)` 的每个候选接收者都支持库方法 `get`。
[成员选择](../internal/analysis/inference/inference.go)保留各分支及各自的类型实参。
[调用推导](../internal/language/module/library.go)按当前需求分别计算返回类型、回调上下文或泛型实参，再合并结果。
在这里可以继续查找两种值共有的成员。任何一支缺少结果类型都不能单独取另一支。
仓内自定义的同名方法不参与库签名投影。与此不同，`(Row | Other)[]` 只有一个数组接收者。

`Object.values(table).map(convert)[0].save()` 可以把一个仓内类型传给另一个仓内函数，最终定位到第三个文件里的方法。

1. 语言适配器提供[库模型](../internal/language/adapters/ecmascript/collections.go)。接收者的最外层或无外层时的内建身份确定可用的签名，同名仓内方法使用自身声明。
2. `Object.values` 的签名从索引签名或数组元素推导 `T`，结果模板为 `T[]`。`map` 从接收者取回调参数类型，从回调返回值推导 `U`，结果模板为 `U[]`。
3. 仓内签名和库签名共享调用点的 `TypeArgument`、[实参求解](../internal/analysis/types/arguments.go)与[类型替换](../internal/analysis/types/substitution.go)。
   [库签名实例化](../internal/analysis/types/library.go)为回调参数和输出分别提供替换环境。显式实参优先，推导无需先发布调用关系。
4. 外部库调用本身保持在发布范围外。取出元素后可以继续解析仓内成员，`save` 的调用证据才进入公共图以及文件、目录依赖。

[外部声明摘要](languages.md#声明环境)也能提供接收者的类型实参。
适配器在 `Library.Applications` 中登记可引用的模型名称。读取时按模型的构造槽位检查实参数量，
将已知类型依序放入 `TypeReference.Operands`。它们和源码中通过 `Application` 定位的实参使用同一套
类型替换规则，无需创建虚拟调用点。见[声明实参和回调测试](../internal/pass/pipeline/array_callbacks_test.go)。

例如 `Promise<Row[]>` 的 `then` 先为成功回调提供 `Row[]`，再由数组模型为 `map` 的回调提供 `Row`。
`Promise<Row>[]` 只能先使用数组模型。每次选择只消费最外面一层，内层保留原有的类型实参和绑定。

[类型投影](../internal/ir/signatures.go)可以按顺序组合。例如，适配器给单个成功回调的
`then` 声明两个步骤，先取回调返回类型，再按语言提供的等待协议取结果类型。
`resolve` 只需要第二步。`finally` 直接复用接收者的类型实参。共享求解器按投影路径读取依赖，
并将结果代入库签名。后端无需根据方法名重新判断类型。见[中间事实测试](../internal/pass/pipeline/expression_typing_test.go)。

映射的输入和输出可以来自不同位置。以 `Array.from(source, ({ item }) => item)` 为例，
第一个类型实参 `T` 来自 `source` 的同步迭代元素，第二个实参的回调获得 `(T, number)` 上下文。
回调的结果独立推导 `U`，整个表达式返回 `U[]`。明确省略回调时才使用 `T[]`。
普通 `rows.map(fn)` 已经从接收者取得 `T`，调用处只需求解 `U`。
这两种形式均使用现有的类型实参槽位、迭代投影和回调签名。

[模块绑定](../internal/language/module/library.go)根据接收者选出模型，并在谓词的声明作用域解析目标类型。
共享分析把模型与调用点组合为 `LibraryCall`。回调上下文和回调结果推导都读取 `LibraryCallback.Argument`。
例如 `xs.select(options, (index, item) => …)` 的回调位于实参 1，元素位于回调形参 1。
若只改变实参顺序，谓词测试的形参位置仍然有效。[模型测试](../internal/analysis/types/library_test.go)覆盖这些位置独立变化的情况。

对于集合链，前一次调用的输出直接作为下一次调用的接收者。以 `rows.filter(isRow).map(f).flatMap(g).sort(compare)` 为例，
只有唯一绑定或直接传入的谓词明确测试元素参数时，才用它声明的类型收窄输出。普通布尔回调和无法解析的谓词保留原元素类型。
`map` 传递回调结果，`flatMap` 展开一层数组，`sort` 把最终元素类型提供给两个比较参数。
`flat` 和 `flatMap` 共用 [Flatten](../internal/analysis/types/composition.go)。每步只展开数组或元组，
标量和 Promise 保持原样。深度由签名约定或调用处的整数字面量决定。每步消耗 `TypeSteps`，类型稳定后提前结束。

`rows.reduce<State>((state, row) => step(state, row), initial)` 的状态与元素可以有不同的类型。
`IterationState` 将初值实参和回调状态参数关联起来。状态参数与最终结果读取同一个调用点的 `TypeArgument`。
显式类型实参优先，其次使用初值类型。只有确定省略初值，且模型通过 `WhenOmitted` 声明了可用的迭代协议时，才从接收者取首个产出值的类型。
默认要求提供初值。初值未知或被展开实参遮住时，仍可独立推导 `row` 和索引。
这里按签名约束状态类型在各轮保持一致，未模拟每次回调对状态值的修改。
[集合与迭代测试](../tests/semantics/typescript_collections_test.go)验证跨文件目标和文件、目录依赖。

[跨文件测试](../tests/semantics/typescript_signatures_test.go)覆盖类型形参的作用域、索引选择、回调结果和同名遮蔽。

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

`load()` 中的标识符指向局部变量，调用目标是另一个文件的函数。两条事实各自保留源码位置和依据。

1. `names` 把 `load` 绑定到局部声明，把初始化表达式中的 `fetchItem` 绑定到导入的函数。
2. `callables` 沿这两个绑定找到函数声明。函数的 `Signature` 已在定义环境中解析。
3. `inference` 用函数声明查返回类型，得到 `Item`，再据此选择 `Item.save`。
4. `calls` 分别消费函数值绑定和成员选择。投影后，`run` 读取 `load`，调用 `fetchItem` 和 `Item.save`。

[模块语言](../internal/language/module/callables.go)按位置追踪不可变别名。对于可能重新赋值的函数变量，先从调用位置找到到达定义，
再按 `ValueFlow.WriteSources` 回到各次赋值的右侧，合并并去重有证据的目标。遇到循环别名或无法证明的来源就停止。
Go 和 TypeScript 在声明顺序确定后，通过 `ValueFlow.FunctionLiterals` 将完整的函数表达式范围映射到声明。
`CallableBinding` 保存调用点的目标，`Call.CalleeSpan()` 区分计算得到的被调用表达式与其内部的调用。
例如 `func(){ work() }()` 产生两条调用，外层调用指向函数字面量，字面量内部调用指向 `work`。
[Go](../internal/language/adapters/golang/callables.go) 对具名函数保留多次赋值提供的候选，
对字面量要求能直接定位表达式或通过[稳定的局部绑定](languages.md#go)追溯到它。
需要接收者的调用仍由成员选择解析。表达式可以使用函数的签名，即使所在闭包没有可发布的调用归属。
[阶段测试](../internal/pass/pipeline/passes_test.go)在生成调用边前检查函数候选与结果类型。

### 方法值与调用签名

```ts
interface Service<T> { load(): T }
interface Options<T> { load: () => T }

function run(s: Service<Item>, options: Options<Item>) {
  const f = s.load
  f().save()
  options.load().save()
}
```

[函数值分析](../internal/language/module/invocation.go)分别回答两个问题。调用表达式能取得什么类型？源码把哪个声明的值交给了这次调用？

| 表达式 | 推导所用的事实 | 跨声明关系 |
|---|---|---|
| `s.load` | `callables` 在 `f` 的调用位置保留原始成员表达式。`inference` 选择方法，保留接收者的 `T → Item` 替换。 | 读取 `Service.load` |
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
见[调用目标测试](../tests/semantics/callable_binding_test.go)和[返回值测试](../tests/semantics/typescript_value_flow_test.go)。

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
2. `callables` 分别保留 `a.load`、`b.load` 的位置。`inference` 独立实例化两个签名，再合并结果为 `Row | Other`。
   只有每个分支都提供 `save` 时才能解析下游调用。条件表达式和具名回调使用同样的合并规则。
3. `calls` 按声明去重，对 `Service.load` 只发一条调用边。某个分支只有签名时，保留可推导的结果，省略不完整的目标集合。
   反过来，目标全部已知但有返回类型未知时，保留目标，停止下游推导。

[阶段测试](../internal/pass/pipeline/callable_values_test.go)检查求解依赖，[跨文件测试](../tests/semantics/callable_values_test.go)核对三层图的证据。

### 属性中的函数值

```ts
function run(flag: boolean) {
  const task = { execute: load }
  if (flag) task.execute = refresh
  const saved = task.execute
  task.execute = cancel
  saved()
  task.execute()
}
```

属性名、属性在某次读取时保存的值和调用目标是三份事实。上例中，`saved()` 可以调用 `load` 和
`refresh`，最后一次直接调用只能到达 `cancel`。两次读取都能沿属性键导航到同一位置。

1. [成员值流](#成员值流)记录每个根绑定发生过写入的键。只在当前键或动态键可能被写入时回查前驱，
   这样其他属性的写入不会阻断闭包中的读取。
2. [联合求解](../internal/analysis/inference/inference.go)把到达写入附在读取位置的 `Selection` 上。
   直接调用、方法复制和返回类型推导共用这份事实。展开对象时保留展开位置的来源。
3. [调用解析](../internal/language/module/calls.go)沿右值回到函数声明，合并每条可达路径。
   某条路径仍可能读到初始值时，还需检查字面量属性或展开来源。任一来源不明时保留调用缺口。
   复制链按表达式位置缓存，循环不能为自身提供证明。遍历和合并消耗 `FlowSteps`。

对于语言适配器标明可替换的普通方法，`task.execute = refresh` 的 `writes` 指向原方法声明。
随后 `task.execute()` 读取同一声明，`calls` 指向 `refresh`，返回值也由赋入的函数提供。
赋值前复制出的函数保留原有目标。若赋值只在部分路径上发生，还要合并未改写路径的原方法。
当未知写入使当前值无法确定时，保留成员声明，停止推断实现。getter 和 setter 继续按访问器规则选择。
这项追踪限于现有局部成员值流，不推断任意被调函数对实例的修改。

同一个声明既持有函数体又是调用目标时，图用 `calls` 表达这次使用。属性与实现分属不同声明时，
属性保留 `reads`，`calls` 指向实现。单独的函数类型注解只提供签名。

[阶段测试](../internal/pass/pipeline/callable_values_test.go)检查写入来源、结果和目标，
[跨文件用例](../tests/semantics/callable_values_test.go)覆盖重新赋值、分支、复制、展开和字段初始化。

### 跨函数值流

```ts
// api.ts
export function run(job: { execute: () => void }) {
  job.execute()
}

// app.ts
run({ execute: load })
run({ execute: save })
```

`execute` 的类型给出了调用签名。两个调用点分别传入 `load` 和 `save`，因此 `run` 的函数体
对两个实现都有潜在依赖。调用边定位在 `job.execute()`，每条边的 `callable_argument` 证据定位在
提供相应函数的实参。多个调用点传入相同实现时，同一条边保留各自的证据。

1. [实参绑定](../internal/analysis/flow/arguments.go)读取 `calls` 已唯一绑定且置信度至少为
   `constrained` 的调用。按被调声明和位置，把调用点登记到形参的入口定义。
   即使某个调用省略了实参，或展开参数使槽位不明，也保留这次输入，防止误用其余调用点的结果。
2. [分派](../internal/language/module/dispatch.go)只处理尚无目标的调用。从读取位置沿唯一到达定义
   和复制链回查形参。读取对象上的单个静态属性时，分别检查调用方与被调方的直接写入。
   已有写入可能改变该键、后续展开可能覆盖属性、转发成环或任一输入未知时，保留调用缺口。
3. 所有已登记输入都能提供函数值时，合并为 `speculative` 候选。快照可能缺少调用方，
   候选只描述已观察到的依赖。推导不回写共享签名，也不把某个调用点的实参类型传播到其他调用点的返回值。
   转发查询按位置和属性键缓存，索引与遍历消耗 `FlowSteps`，实参绑定与调用证明受 `Evidence` 限制。

[Go](languages.md#go) 和 TypeScript 共享上述实参绑定与分派。Go 通过词法对象确认稳定来源，
将调用点、复制和入口形参分别记录为 `CallResult`、`AliasValue` 和 `ParameterSites`。
固定参数表要求实参数与槽位数一致。无法对齐的调用保留为未知输入，避免只采信其他调用方。

对结构体字段，分派按接收者的值来源追踪 `MethodResult`。选择器和 `ObjectValue` 所属的结构体声明必须一致。
例如 `Use(Job{Run: load})` 与 `Use(Job{})` 都到达 `job.Run()`。后者省略的直接字段为零值，
没有候选目标。前者为 `load` 提供一条 `callable_argument` 证据。如果所有输入都省略该字段，调用仍保留缺口。
未知输入会阻止合并。调用接收者未经过参数时，稳定初始化值提供 `callable_binding` 证据。
字段的读取关系单独指向声明。见[阶段测试](../internal/pass/pipeline/parameter_dispatch_test.go)。

测试文档向非测试函数注入的替身只属于测试上下文。实参绑定按本轮 [TestTag](document.md) 跳过
这类输入，保留测试调用生产函数的原始依赖。见[阶段测试](../internal/pass/pipeline/parameter_dispatch_test.go)
和[跨文档用例](../tests/semantics/parameter_dispatch_test.go)。

### 上下文类型

`store().visit(row => row.save())` 中，`store()` 的结果类型从函数流向调用方，
`row` 的期望类型（Expected Type）则从 `visit` 的形参签名流向实参中的回调。
两个方向在同一轮 [Inference](../internal/analysis/inference/inference.go) 中按需求解。
`store` 的返回类型既可以是具名接口，也可以是内联对象类型 `{ visit(fn: (row: Row) => void): void }`。
两者都需要前端保留方法的形参和返回签名。
嵌套对象内的泛型方法也能提供签名。对 `Handler<T>.handle<U>(box: Box<U>, value: T)`，
外层实例提供 `T`，内层 `U` 保留自己的声明身份。分析器仍能定位 `Box` 上的已知成员，或借助 `U` 的上界查找成员。
[回归用例](../tests/semantics/typescript_context_test.go)也覆盖了重载无法唯一确定的情况。

对于[从对象和键推导签名的工厂](languages.md#声明环境)，返回的泛型实例先记录原始调用位置。
只有消费该签名的方法需要上下文时，求解器才读取该位置的 `TypeArgument`。它从对象和字面量键推导成员类型，
回调实现不参与推导自己的输入。这样即使接收者先于成员签名到达，后续求值也能保持同一实例的身份。
[中间事实测试](../internal/pass/pipeline/passes_test.go)分别检查实参来源和回调的依赖。

1. 语言适配器为表达式记录一条通往直接上下文的 `TypeContext`。注解提供起点，调用实参、属性、
   数组元素、形参和返回表达式各自保留一步投影。括号与条件分支沿用外层期望类型。
2. 调用位置通过 `CallableBinding` 或成员选择确定唯一声明。
   [ArgumentBinding](../internal/ir/calls.go) 用调用位置、声明和槽位查找形参类型。
   此时尚未发布调用边。Go 的 `arguments` 在调用分类后复用相同的槽位模型，另存接口派发需要的具体实参证据。
3. `row.save()` 需要接收者时，`row` 的绑定读取 `ExpectedTypeKey`。
   [上下文规则](../internal/language/module/callbacks.go) 在签名定义处解释回调形参类型。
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
  [Awaited](../internal/analysis/types/evaluation.go) 解开外层 Promise，内层箭头函数得到 `Handler`。
  同步函数保留 Promise，数组中的元素也保留自己的包装。
- 简单赋值和逻辑赋值（`??=`、`||=`、`&&=`）从左侧声明读取契约。变量和形参读取声明类型，静态成员从接收者类型查找属性。
  前一次写入的值不能充当下一次写入的契约，回调参数自己的注解优先。
- 调用的形参直接写作 `T` 且需要从当前实参推导时，字面量先从[泛型上界](#泛型上界与成员查找)得到 `Hooks`。
  如果反过来先读本次调用的 `T`，回调就需要从它所在的字面量推导自己的签名。
  实际类型实参仍由整个对象推导，因此 `configured.label` 得以保留。显式类型实参优先，解析失败时保持未知。

[阶段测试](../internal/pass/pipeline/passes_test.go)检查这些路径在推导时直接读取的事实。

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

`signatures` 在 `run` 的声明环境中把 `typeof choose` 绑定到函数符号。此时只需知道引用的是哪个函数，
即使 `choose` 在另一个文件中稍后才编译，结果也与文件顺序无关。
`inference` 读取 `choose` 的第一个形参作为 `input` 的期望类型。数组回调拿到的元素类型仍是 `T`，
访问 `choice.name` 时才沿[泛型上界](#泛型上界与成员查找)找到 `Choice.name`。
`typeof choose` 只提供签名，调用边仍需实际调用的证据。

[阶段测试](../internal/pass/pipeline/passes_test.go)检查期望类型的输入与求解时机。
[跨文件用例](../tests/semantics/typescript_context_test.go)覆盖同名遮蔽、类型别名、泛型接收者和未知槽位。

### 形参位置与剩余参数

回调的形参类型可能来自另一个声明的整组参数。以下例子中，`rows.map` 的接收者类型取决于 `run` 的第二个形参。

```ts
interface Job<T> { run(key: string, rows: readonly T[]): void }
type Forward<E extends Job<Row>> = (...args: Parameters<E["run"]>) => void
const inspect: Forward<Job<Row>> = (key, rows) => rows.map(row => row.save())
```

[模块规则](../internal/language/module/evaluation.go)在定义处读取具名签名、函数类型或库回调，保留泛型替换环境。
[共享类型系统](../internal/analysis/types/parameters.go)将形参表表示为固定位置和可选的剩余参数，提供两种查询。

- `ParameterAt` 读取一个位置。超出固定部分时，减去固定形参数量，再按相对位置读取剩余元组，或取同质数组的元素类型。
  上例中 `E["run"]` 选出 `Job<Row>.run`，`Parameters` 保留两个位置，所以 `rows` 的类型是 `readonly Row[]`。
- `ParameterSuffix` 从给定位置取得余下的参数。`Parameters<F>` 从位置零开始，`(key, ...args)` 中的 `args` 从位置一开始，
  此时 `args[0]` 和上例的 `rows` 取自同一位置。

拼接或截取参数时，`TupleView` 保存原始类型和位置。工作队列只为实际使用的槽位登记依赖，
避免把求解过程中暂时未知的元素写入一个新的元组。迭代整个序列时才读取所有固定位置，数组尾部只需取一次元素类型。
循环引用、越界和未知来源不提供目标。查询接受 `TypeSteps` 预算约束。

见[位置与预算测试](../internal/analysis/types/projection_test.go)和[跨文件回调用例](../tests/semantics/typescript_context_test.go)。

### 成员选择与调用

名称绑定先处理不依赖接收者类型的引用，按文档把需要接收者的引用序号保存在 `MemberUses`。
在 Go 中，`pkg.F` 可能引用导入包的函数，`Box.Copy` 也可能是跨文件类型的方法表达式。
先检查已绑定的包身份，再决定走名称绑定或成员选择。Go 的 [签名提取](../internal/language/adapters/golang/extract_signatures.go)
保留上游给出的顺序，[签名解析](../internal/language/adapters/golang/signatures.go)在本轮材料中确定类型身份。

TypeScript 的 [类型注解](../internal/language/module/annotations.go) 在定义位置解释。
链式表达式可能需要先查找中间成员才能求出下一步的接收者类型，这部分查找留在求值的固定点内。
Go 在 `inference` 推导接收者类型，再由独立的 `members` 确定成员。Python、TS 和 TSX 在 `inference` 中联合求解这两类事实。读取属性、写入属性、调用方法各自过滤合法目标。
当语言只有构造器、参数注解或动态调用线索时，调用阶段仍由语言规则解释这些线索。

## 函数摘要

TS / TSX 在构建控制流图时记录可达的返回表达式，作为该函数的 [FunctionSummary](../internal/ir/flow.go)。
表达式箭头函数有一个隐式返回。嵌套函数有独立控制流入口，异常退出没有返回值。
包含可达的不透明控制转移时，函数体不给出摘要。显式返回注解继续由 `signatures` 解析。

调用者需要返回类型时，`inference` [按需读取摘要](../internal/language/module/returns.go)，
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

两个调用共用 `wrap` 的函数摘要和签名。`first.execute()` 只依赖 `load`。分析需要同时知道
返回表达式读取了哪个形参，以及哪次调用提供了这个形参。若先合并所有调用方的实参，
`save` 也会错误地成为候选。

1. 控制流保留显式返回注解下的可达返回表达式。`DeclaredResult` 让注解继续决定结果类型。
   `MayOmitValue` 记录可能走到函数末尾、空返回或显式返回空值的路径。
   `finally` 替换原返回时，一并替换这条路径的值来源和缺失标记。
2. [调用绑定](../internal/analysis/flow/arguments.go)把唯一确定的同步调用连到被调声明。
   只有每条正常出口都提供返回表达式时，才记录 `ResultBindings`。异常退出不产生值。
3. [分派](../internal/language/module/dispatch.go)从尚未解析的调用回查返回表达式。
   进入函数体时记录本次调用，遇到形参时回到上一层调用环境，按槽位读取该次实参。
   因此 `wrap(load)` 与 `wrap(save)` 可以各自求解。`factory()()` 的外层调用也从内层表达式取值。
   缓存键包含调用环境、读取位置和属性键。遇到递归依赖或未知分支，保留调用缺口。
4. 调用关系定位在实际使用处，`callable_result` 证据指向产生函数值或对象的调用。
   当每条路径都能证明所选属性本身持有函数体时，还可补齐该属性的引用绑定。
   单独保存函数值的变量和属性仍保留自己的声明身份。

这些候选采用 `speculative`，不按实参常量裁剪分支。同步分派不穿透 Promise 和生成器。
[阶段测试](../internal/pass/pipeline/parameter_dispatch_test.go)检查摘要、调用点与属性绑定，
[公共图测试](../tests/semantics/returned_callable_test.go)覆盖多调用点、嵌套转发、返回闭包和异常清理。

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
`list()` 提供的 `Entry[]` 足以让这条依赖链开始求解。

- `control flow` 给直接传入的内联回调建立独立的返回摘要，用整个函数表达式的源码范围标识它。
  这份事实只供分析使用，公开图中的调用仍归属外围声明。
- `callables` 处理 `items.map(project)` 中的具名回调。它和普通调用共用名称绑定、别名与到达定义，
  因此 O1 也会保留影响 `project` 的写入。传入函数值本身不会产生直接调用边。
- `inference` 选定签名后，调用结果依赖调用点的类型实参，实参按签名约束[读取回调结果](../internal/language/module/callbacks.go)。
  显式输出类型实参优先，之后按回调的返回注解或可达返回表达式求值。未知结果不会回退到输入元素类型。
  未消费的返回摘要无需执行类型推导。

[库签名](#库签名实例化)对 `map` 的回调结果增加一层数组。
[flatMap](../internal/analysis/types/composition.go) 对每条联合类型分支展开一层数组，标量成为单个元素，再合并各分支。两者都不会隐式等待 Promise。
例如回调返回 `Row[][]` 时，`map` 得到 `Row[][][]`，`flatMap` 得到 `Row[][]`。
回调返回 `Promise<Row[]>` 时，两者都得到 `Promise<Row[]>[]`。

[流水线测试](../internal/pass/pipeline/array_callbacks_test.go)检查求解依赖和调用归属，
[跨文件测试](../tests/semantics/typescript_arrays_test.go)核对 O1、O2 的结果和三层图证据。

## 固定点求解

符号之间的依赖可以成环。循环体的一次赋值会改变下一轮循环头的输入，两个文件也可能相互转导出。
一个 Pass 可以组织多个相互依赖的 Analysis。每当事实变化时，只重新处理读取过它的任务。所有相关任务都已读取最新输入时，分析达到固定点。
此时仍可能存在没有证据的目标。

[Worklist](../internal/analysis/fixpoint/worklist.go) 负责按首次入队顺序调度、合并重复通知、检查取消和传递错误。
每次求解使用独立的队列。相同基本块、表达式或导出事实复用同一个任务，任务直接携带本轮状态。
控制流和导出链接有已知的传播方向。求值过程中才发现的依赖由 [Solver](../internal/analysis/fixpoint/solver.go) 跟踪。

**Pass 决定何时开始求解，Analysis 定义如何推导事实，Solver 决定下一步执行哪个任务。**
`inference` 将表达式类型和成员选择作为两种事实共同求解。每个任务对应一种分析在一个位置的计算。
读取一个还没有答案的事实，也会登记依赖并调度它的生产者。只有生产者报告变化，求解器才唤醒它的读者。
已经收敛的事实可以直接复用。`references` 和 `calls` 在求解结束后各执行一次。

以 `if (x instanceof Holder) x.job.Run()` 为例，`Holder.job` 的声明类型为 `Job`。

```text
guard operands → flow conditions
                       ↓
                  type narrowing
                       ↓
inference         type(x) = Holder
                       ↓
                  select(x.job) = Holder.job
                       ↓
                  type(x.job) = Job
                       ↓
                  select(x.job.Run) = Job.Run
                       ↓
references → calls → discover uses → roles → lower dependencies
```

箭头表示事实如何传给读者。表达式分析需要成员声明，成员分析也需要表达式类型。
`O1` 和 `O2` 从本轮选中的成员使用和调用注解出发，按需发现这些依赖。`O0` 跳过求解。
模块语言的成员规则要求接收者类型唯一，同一类型的证据可以增强。已知接收者上查不到成员也是确定的结果，可以阻止同名猜测。
[联合推导测试](../internal/analysis/inference/inference_test.go)覆盖带环的证据增强、无关任务不重跑，以及预算不足或取消时两类事实一起丢弃。

| 分析 | 任务及初始来源 | 再次调度的条件 | 预算 |
|---|---|---|---|
| [前向数据流](../internal/analysis/flow/dataflow.go) | 从各执行入口出发的基本块 | 后继块首次可达，或合并后入口状态改变 | FlowSteps |
| [联合推导](../internal/analysis/inference/inference.go) | 声明类型、表达式、期望类型、函数结果或成员位置 | 新类型、成员选择或增强的证据唤醒已登记的读者 | TypeSteps |
| [导出链接](../internal/analysis/binding/exports.go) | 从导出项和声明开始，沿转导出规则传播 | 首次发现某个目标或证据增强 | Evidence 按规则和不同的事实计数 |

一个任务等待执行时可以收到多次通知。它执行时直接读取最新状态，所以只需排队一次。
执行前先移除待处理标记，这样即使一个基本块的后继是它自己，回边带来的变化也能触发下一轮。
导出表的候选顺序取决于事实的首次发现顺序，证据增强只更新原位置。

一种表达式可以依赖多个输入。例如 `left ?? right` 的两侧都能提供类型时，
相同类型合并，其他情况保留为联合类型。求值规则在同一轮登记两个输入，任一输入变化都能重新唤醒它。
语言适配器识别空值分支和词法接收者，成员解析与调用解析继续消费求解后的类型。
[分层评测](corpus.md#依赖覆盖)分别衡量能否找到依赖、识别调用和提供完整证据。

每种分析都需要说明变化如何收敛。例如转导出的目标来自有限的声明，每份证据只能向更高的置信度移动。
调度器在队列清空时再检查一次取消。分析成功后才能将结果交给后续 Pass，失败时丢弃本次求解的临时状态。
[调度测试](../internal/analysis/fixpoint/worklist_test.go)覆盖队列顺序、循环回边和失败中止。

### 数据流求解

[共享求解器](../internal/analysis/flow/dataflow.go)沿 CFG 向前传播。每个执行入口从空环境开始，其余基本块初始不可达。
不可达的前驱不参与合并。已经到达但没有类型证据的路径会使汇合处失去该证据。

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
每当基本块首次可达或入口状态改变，求解器将它加入工作队列。可达定义来自有限个源码位置，
类型证据在合并时只能减弱或消失。队列清空时达到固定点，此时各 Pass 按稳定的块入口状态重放有序读写，
只为最终结果记录证据。取消或耗尽预算时整轮编译失败。

[结构化控制流](#结构化控制流)保留各语言的求值顺序。Python 的 `for` 只在取到元素时写入目标，正常耗尽进入 `else`，`break` 绕过它。
TS / TSX 的 `for` 在 `continue` 后仍执行更新表达式，`do … while` 先执行循环体再检查条件。
建图时按嵌套层次分别确定 `break` 和 `continue` 的目标。
`with` 等尚未展开内部控制流的语句可能隐藏循环跳转。此时保留跳出、继续迭代和顺序执行三种可能，避免误用正常出口上的类型证明。
[固定点测试](../internal/analysis/flow/reaching_test.go)、[Python 用例](../tests/semantics/python_reaching_test.go)
和 [TS / TSX 用例](../tests/semantics/typescript_flow_test.go)分别检查中间证据与最终调用目标。

## 依赖发现与细化

一个名称指向谁、它如何使用这个目标、证据有多强，可以分别回答。两个分析阶段通过同一份[使用与绑定模型](ir.md#使用位置与候选证据)把结果交给后端。

1. [Dependency Discovery](../internal/analysis/dependency/discovery.go) 将引用、调用和资源的解析结果按源码位置组织为 `Use`。
   `UseSite` 记录语法来源、序号、所属声明和直接导入项。每份目标证据形成一个 `UseBinding`，保存目标、依据、置信度和可选的证据位置。
   空候选集表示尚未找到目标。已确定的调用角色和复合赋值的读写角色随绑定保留。
2. [Dependency Refinement](../internal/analysis/dependency/refinement.go) 在已有绑定上补充 `Role` 集合。例如 Go 适配器根据目标声明判定类型用途，
   通用规则补充隐式读取和词法捕获。不同候选独立细化。`x += y` 的 `x` 同时读写，内层函数还可能捕获它。

例如 `item.save()` 可能既有接口方法目标，也有满足实参证据的实现候选。
每个候选独立携带置信度。`O1` 下只要其中一个目标跨文件，就保留整个使用位置的候选集参与细化。
[后端 Lowering](backend.md#lowering) 根据各自的角色生成依赖和导航记录。

## 设计依据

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
  [LLVM](https://aosabook.org/en/v1/llvm.html) 章节说明 Pass 对分析结果的依赖。这里由分析目标选择工作范围，全局顺序和语言登记表确定执行顺序与参与者，阶段测试验证事实何时可用。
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
