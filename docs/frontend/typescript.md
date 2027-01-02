# TypeScript 从 checker 证据到调用目标

`context.store.add(["two", "three"]).flush()` 包含两次调用。第一处需要回答两个问题。
`add` 具体执行哪段方法体？这组实参使它返回什么类型？[类方法重载案例](../../tests/cases/testdata/typescript/calls/method-overloads/)让两个问题的答案可以分别验证。

```ts
class Store {
  add(item: string): Single
  add(items: readonly string[]): Batch
  add(input: string | readonly string[]): Single | Batch {
    return typeof input === "string" ? new Single() : new Batch()
  }
}
```

排查其他调用时，可以按问题跳到对应规则。

| 问题 | 证据 |
|---|---|
| 名称来自哪个模块，外部类型是否可见 | [模块绑定](javascript.md#模块绑定) · [声明环境](#声明环境) · [标准库类型模型](#标准库类型模型) |
| 调用位置能看到哪些成员 | [接收者类型](#编译器提供的接收者类型) · [可见性](#可见性与类型关系) · [联合类型收窄](#联合类型的条件收窄) |
| 一个方法调用如何落到具体声明 | [函数与方法重载](#函数与方法重载) · [调用证据](#成员选择与调用证据) · [方法契约](#方法契约) |

## SDK 的三个层次

1. **Parser** 按文档生成 AST。[提取器](../../internal/frontend/ecmascript/extract.go)给两个签名和一个实现分别登记名称、声明范围、参数作用域和引用。
2. **Binder** 提供同一文件里的符号归属。[单文件投影](../../internal/frontend/ecmascript/syntax.go)按符号检查声明组。
   相同的拼写可能来自另一个类、静态侧或实例侧，不能单独证明它们共用实现。
3. **Program 与 checker** 结合项目输入在使用位置回答名称、类型、签名和成员问题。
   [虚拟项目](../../internal/frontend/ecmascript/tsprogram/provider.go)把已提供的仓内源码和依赖声明分别放在 `/src/` 与 `/node_modules/`，
   再加入 SDK 自带的标准库。宿主只暴露本次输入。补入一份声明后，原来的 AST 位置可以得到不同的类型证据。

## 如何转换为 Semantic IR

[重载检查](../../internal/frontend/ecmascript/tsprogram/member.go)要求同一作用域中的签名连续出现，最后只有一个实现。
前端把实现序号放在 `Facts.DeclarationGroups` 首位，后面保留各签名的序号。[符号索引](../ir/README.md#声明与符号身份)由此得到一个逻辑符号、三个可导航声明。
共享成员查找和方法名候选查找只把实现交给分派。接口里只有多个签名时，这条规则无法给出实现。

| 使用位置 | 调用目标 | 后续成员依据 |
|---|---|---|
| `store.add("one")` | `Store.add` 的方法体 | checker 选中的签名返回 `Single`，可以继续选择 `inspect` |
| `context.store.add(["two", "three"])` | 同一个方法体 | checker 选中的签名返回 `Batch`，可以继续选择 `flush` |

[接收者适配](../../internal/frontend/ecmascript/receiver_evidence.go)准备项目输入，批量查询 checker 或调用方提供的类型服务。
[成员证据转换](../../internal/frontend/ecmascript/member_lowering.go)先将直接选中的成员映射到本轮声明，再处理依赖这些声明的值流投影。
投影缺少任何一条路径的证明时，保留已知为空的选择，阻止退回到赋值前的目标。
类型空间、值空间和命名空间分别检查。例如 `import type` 可以解释注解，不能证明运行时构造调用。
对于调用方提供的依赖，[外部声明检查](../../internal/frontend/ecmascript/tsprogram/ambient.go)可以确认来源，
直接调用还要核对调用方式和签名。外部来源不会创建仓内声明节点。

## 解码结果与断言

```ts
interface User { id: number }
function read(raw: string) {
  const data = JSON.parse(raw)
  const user = data as User
  return [data.id, user.id]
}
```

同一对象的两次读取具有不同的静态证据。标准签名的 `any` 可以解释 `data.id` 的动态访问。
`user.id` 在断言位置之后能定位到 `User.id`。断言不检查输入内容，不能证明运行时存在这个字段。
应核对 checker 选中的签名，避免把同名的仓内函数识别成标准库。见[反序列化案例](../static-analysis-limits.md#反序列化与显式-any)。

## 如何参与 Pipeline

[ECMAScript 计划](../../internal/frontend/ecmascript/adapter.go)同时服务 [JavaScript](javascript.md) 和 [TSX](tsx.md)。
`Prepare` 提交模块目标和导出，跨文件链接后由 `Link` 绑定导入与继承。
`Bind` 先建立名称绑定，再按成员位置批量查询 checker，把结果写入选择和引用。
`PrepareCalls` 准备写入、可达定义和接收者操作数。
共享[调用解析](../compiler/pipeline.md#调用解析的证据)还要考虑属性替换、实参传递和返回的函数值，避免从函数类型直接推断执行体。

## 验证与维护

运行 `make test-cases CASE=typescript/calls/method-overloads`。签名仍须可导航，两次调用都只指向实现，后续调用各自命中正确的类。
可用 `DUMP_AFTER="call resolution"` 查看调用阶段的结果。

重载到源码端点的选择属于 CodeGraph。检查 SDK 恢复行为时，可以单独构造含未知输入的 `Promise.all([missing, pending])`，
对照固定元组的输入与输出槽位。[当前补充](../../internal/frontend/ecmascript/tsprogram/binding_input.go)只在选中内嵌元组重载并能独立确认槽位时使用，
不推广到任意同名函数。若 SDK 能直接保留这些槽位，先用[参数测试](../../internal/compiler/pipeline/arguments_test.go)验证再删除补充。
对于返回类型由 checker 推断的解码函数，适配器沿选中的实现核对唯一返回表达式。
[动态接收者案例](../../tests/cases/testdata/typescript/diagnostics/dynamic-receiver/)同时验证函数调用、只读循环绑定和字段访问。
更多边界见[声明环境](#声明环境)和[静态分析的边界](../static-analysis-limits.md)。

## SDK 与语法节点

TypeScript Go SDK v7.1.2 要求 Go 1.27 或以上版本。源码和配置解析使用区分大小写的虚拟文件系统。
`class extends` 的基类是值表达式，`implements` 和 `interface extends` 引用类型。
适配器通过 SDK 的 `GetHeritageClauseElementName` 读取两种节点，保留限定名和类型实参的源码范围。

JavaScript、TypeScript 和 TSX 共用[模块绑定](javascript.md#模块绑定)。下文按使用位置说明 checker 提供的证据、适配器的投影和已知限制。

单文件声明、导入、显式导出、具名引用和调用优先使用 SDK 语法节点。
[元属性与语句标签](../../tests/cases/testdata/typescript/imports/syntax-names/)中的名字不参与词法值查找。
`import.meta` 与 `new.target` 由 SDK 的 `MetaProperty` 表示，`ast.IsLabelName` 同时识别标签定义和跳转目标。
普通变量和后续的属性访问仍各自提取引用。
JS、TS 和 TSX 的成员推导由 [TypeScript checker](#编译器提供的接收者类型) 负责。
Partial Compilation 只使用本轮接纳的文件和显式提供的依赖。无法在当前快照定位声明时，保留未解析的使用位置。

JS、TS 和 TSX 的静态键、解构、回调和成员写入结合 SDK 节点与到达定义判断。
动态键、未知回调实参、缺少声明环境的重载和无法验证的跨调用写入仍可能缺边。

## 编译器提供的接收者类型

[提取控制流](../../internal/frontend/ecmascript/flow.go)时，Frontend 在文档的 `Values.Syntax` 中记录函数体最后一条操作直接返回的表达式位置，
并保存包含模块在内的执行体数量。前者用于跨文档核对工厂返回的接收者，后者使对象展开查询在[回收控制流](../collector.md#文档求解完成时)前后计费一致。
函数可能有多个可达出口。`terminalReturns` 只回答末尾操作的问题，所有可达返回值由 Compiler 的函数摘要描述。

调用或下标取值可以改变对象的来源。例如 `Object.values(table)[0].save()` 中，
`Object.values` 属于标准库，`save` 可能定义在仓内。适配器从 SDK 节点识别计算得到的接收者，
在引用和调用上记录 `ComputedReceiver`，推迟来源判断，让 checker 查询最终成员。
[跨文件测试](../../tests/semantics/checker_projection_test.go)在 O1 和 O2 检查该调用及其文件、目录依赖。

例如 `read().toFixed()` 中，`read` 的返回类型可能由含有 `infer` 的条件类型计算得出。
JavaScript、TypeScript 和 TSX 在 [inference](../compiler/pipeline.md#编译顺序) 阶段向同一项目查询属性访问。
TypeScript 和 TSX 的[方法契约](#方法契约)候选也进入这次查询。仅有方法候选时也会查询。
`O1` 先按构建目标筛选读取位置，`O2` 覆盖全部候选。适配器把 SDK 选中的声明映射为
共享 IR 的 `Selection`，供后续引用和调用绑定使用。只有接收者类型时，仍可通过已知的类层次或库模型查找成员。
[tsgo](../../semantics/typescript/tsgo/provider.go) 负责冻结调用方配置，和内置适配器共用 [tsprogram](../../internal/frontend/ecmascript/tsprogram/provider.go) 对 `github.com/buke/typescript-go-internal/v7` 的封装。
默认适配器在同一次查询里核对实际到达的[操作数](../../internal/frontend/ecmascript/tsprogram/projection.go)。
例如，`x.row` 在两个分支分别写入不同的工厂结果，`x.row.save()` 要在两个结果上各自核对 `save` 的声明。
若任一路径缺少证据，适配器保留缺口。对写入后再调用的函数，须在实际调用位置核对参数及签名，才能用返回类型查找下一跳成员。
例如 `job.run = save` 后，`job.run().id` 不能沿用旧方法的返回类型。`run` 的声明可供导航，`calls` 的目标由[到达的函数值](../compiler/analysis.md#属性中的函数值)确定。
显式配置 `TypeScriptProvider` 时，适配器按请求位置接收结果，跳过默认的操作数查询和[摘要转换](#声明环境)。
根包会链接这个 SDK。[生成声明环境](#声明环境)可以同时准备共享分析用的声明摘要和 checker 用的虚拟项目。
也可以直接提供虚拟项目。

```go
// import "github.com/compforge/codegraph"
library := &codegraph.TypeScriptLibrary{
    Files: map[string]string{"models/index.d.ts": "export declare function read(): number"},
    Paths: map[string][]string{"@models": {"../node_modules/models/index.d.ts"}},
}
opts.Components = []codegraph.Component{{Root: "app", TypeScriptLibrary: library}}
```

Batch 接收配置时复制声明项目。每次有待查成员时，适配器把本轮接纳的 JS、TS 和 TSX 源码放到虚拟目录
`/src`，每个有查询的组件使用独立的单线程 Program，启用 `allowJs`。仅本组件源码作为根文件，跨组件导入可继续访问同一快照中的源码。`Files` 提供 `/node_modules` 下的文件，`Roots` 可指定其中要主动加载的声明文件。
两者都使用相对路径。`Paths` 的映射以 `/src` 为基准。

当本轮接纳的 `package.json` 把包名或子路径唯一映射到仓内源码时，适配器将这个入口交给 checker。
例如，`"exports": {"./api": "./api.ts"}` 让 `@demo/core/api` 指向本轮的 `lib/api.ts`。
只给某个导入位置指定目标，不能把它推广到其他文件。调用方显式指定的精确或通配路径优先，
解析冲突时仍由下述检查拒绝证据。配置推导的依赖保持 `Constrained`，不会因此升级为 `Exact`。
[补料测试](../../semantics/typescript/tsgo/provider_test.go)覆盖缺清单、补入清单和同名包冲突。

[编译器宿主](../../internal/frontend/ecmascript/tsprogram/program.go)使用 strict、bundler 模块解析和内嵌 ES2023 声明，不读取工作区或启动 Node。
[标准库事实](#标准库类型模型)从独立的空程序按需提取一次。项目查询按当前快照创建程序，补料或调用
`SetInputs` 后，下次构建会重新查询。`O0` 或没有待查成员时跳过项目 checker。
`tsconfig.json` 由 SDK 独立解析，只为输出路径映射提供事实，项目查询的编译选项保持固定。

查询按文档路径、成员名、接收者和成员的 UTF-8 字节区间匹配。
自定义 `ReceiverProvider` 可按 `MemberSite.StartByte` 所在的语法节点区分两类查询。
属性访问仍以接收者表达式为范围。对于类的方法声明，成员范围覆盖实现方法名，
接收者范围覆盖一条 `extends` 或 `implements` 子句中的最后一个类型名标识符。
例如 `class C implements api.Sink<number> { take(x: number) {} }` 对应 `take` 和 `Sink`。
只处理属性访问的提供方可跳过方法声明。证明签名可赋值后，提供方只返回 `Method: true`
和 `Member` 指向的目标方法名位置。适配器对照已绑定的唯一候选发布方法关系，
方法查询不写入接收者的表达式类型。


只有成员声明全部来自内嵌标准库时，才接纳 `string`、`number`、`boolean` 或元素未知的数组。
编译器还可以单独证明成员来源。例如，虚拟依赖声明 `interface Client { size: number; send(): void; callback: () => void }`。
当接收者类型无法映射到共享 IR 时，`client.size` 的读取和 `client.send()` 的调用仍可归入外部依赖。
`client.callback` 的属性读取有来源，但调用目标仍需独立证据。调用实参照常绑定。
`ReceiverType.CallableProperty` 表示提供方已检查这个位置的函数属性调用。
它和方法声明分别进入成员选择，`ExternalCallable` 表示可确认调用来源。
分析调用时，若发现属性已被写入，撤销该调用的外部来源，继续按可达写入解析。
所有根声明须一致来自内嵌标准库或本轮提供的外部声明。属性冲突或混有仓内声明时保留缺口。
仓内可选字段的[读写证据](#联合与交叉类型)按操作分别检查。默认适配器对[声明摘要](#声明环境)中的可选属性单独核对读取和可选调用。
`ir.Selection.MemberOrigin` 记录来源。来源本身不能推出返回类型，也不增加图的端点。

已有类型和成员选择保持原样。`any`、`unknown` 或位置不匹配时保留缺口。
变量或属性声明冲突、绑定错误时保留缺口。[联合类型的普通属性](#联合与交叉类型)可以分别来自多个无冲突的声明。
对于调用方显式指定的导入，只有编译器解析到同一份唯一且确定的仓内文件时才能采用它的证据。
同一文件可以同时使用 `import type { Result } from "sdk"` 和 `import("sdk").Input`。
默认适配器按[各自的导入位置](../../tests/semantics/semantic_environment_test.go)应用显式映射，保留原始源码和字节范围。
运行时调用 `import("sdk")` 不参与这类静态改写。
若指定目标为空、存在歧义或解析不一致，该文件及其传递导入方均沿用常规分析结果。
此检查不验证整个项目的类型正确性。
当 checker 选中唯一的仓内成员声明时，适配器将声明名的路径和 UTF-8 字节区间写入
`ReceiverType.Member`。共享层用本轮单文件事实校验位置、名称和声明种类，将结果写入
`ir.Selection`。对象字面量按键定位，只有被选中的键才需要成为图节点。
`ReceiverType.Class` 可以单独给出接收者的类。例如，`Child` 继承 `Base.save` 时，
接收者是 `Child`，调用指向 `Base.save`。只返回类的自定义 provider 仍走共享成员查找。

对于 `identity(box.current).save()`，泛型实例化由 TypeScript checker 完成。
例如 `const load = fetchItem; const item = load(); item.save()` 中，checker 给出 `save` 的声明和工厂签名。
适配器沿 `item` 和 `load` 的不可变初始化值定位调用及实际函数，核对签名的声明路径和字节范围。
这条校验可以跨过值导入和重导出，`load` 的读取仍指向局部绑定。重赋值、循环别名和同一执行体内先读后初始化会中断证明。
对于导入的实例（包括 `ns.item`），共享名称绑定必须找到唯一、稳定的值导出。局部 `let` 接收者使用 checker 在读取位置推导的类型。
构造器写入 `this.save` 或显式写入类的 `prototype.save` 时，受影响实例仍可导航到声明，调用需有独立的函数值证据。
[跨文件回归](../../tests/semantics/ecmascript_checker_test.go)核对目标、来源与冲突用例。

若同一类型参数从不同类实参推导，
即使结构相容，也不足以确定唯一的方法实现。函数值属性的读取也不能单独证明调用实现。
重载签名的返回类型可以不同，但用于成员选择的回调形参类型必须一致。
[局部编译回归](../../tests/semantics/type_arguments_test.go)覆盖缺少依赖、补入文件、显式撤销导入三个快照。
[位置校验](../../semantics/typescript/tsgo/provider_test.go)覆盖错误名称、范围和未纳入的路径。

查询位置及成员求解消耗 `TypeSteps`。调用方需要单独控制补充文件的规模，
SDK 内部构建和检查开销不计入该预算。可在创建 Program 前后及遍历期间取消，单次 SDK 操作需等待返回。

## 可见性与类型关系

[作用域分析](README.md#单文件作用域分析)区分函数、块、catch 与循环作用域。
`let` 和 `const` 保留所在块的绑定，`var` 跨过普通块和循环，止于函数、类静态块、命名空间或模块。
被调用名称的引用与调用点[共享词法绑定](../compiler/pipeline.md#依赖发现的输入)。局部箭头函数能成为调用目标，即使模块内还有同名函数。
TypeScript 的接口和类型别名提供类型，函数、变量和参数提供值，类和枚举可同时提供两种含义。
`type T = typeof load` 使用 SDK 的 TypeQuery 选择值声明。本地 `load` 保留 `reads`，
导入的 `load` 通过 `uses_type` 指向原始值声明。`import type` 和 `export type` 允许这类查询，
运行时的 `typeof load` 与 `load()` 仍需值导入。循环转导出复用同一份导出表，
多条路径指向同一声明时合并，指向不同声明时保留受约束的候选。

[多级类型查询](../../tests/cases/testdata/typescript/properties/type-query/)中，
`ReturnType<typeof catalog.files.reader.open>` 依次引用 `Catalog.files`、`Files.reader` 和 `Reader.open`。
Frontend 保留每个限定名的接收者范围和 `TypeQuery` 标记，向 checker 查询对应的值声明。
Compiler 在绑定成员时为每个选择器生成 `uses_type`。这里没有调用 `open`，也不需要沿运行时赋值推断它的实现。
末尾的可选字段可以指向唯一声明。中间接收者可空、根声明冲突或导入解析不一致时，后续成员保留缺口。

当接口与 `const` 工厂同名时，成员调用还需核对实际调用的工厂、其唯一返回值与构造器声明。
不可变副本可以传递这项证据，重复值声明、可写的同名绑定和擦除的导入会中断证明。
限定类型名的前缀按命名空间查找。例如 `type T = S.Ready` 的 `S` 可以指向外层枚举，
即使当前函数有同名形参或类型参数。`typeof S.Ready` 查询值，当前函数的同名形参会遮蔽外层枚举。
同名参数会遮蔽类 `extends` 所读的值，`implements` 和接口 `extends` 仍可使用外层类型。
仅通过 `import type` 引入的类无法提供运行时基类。
函数类型、方法签名、调用签名和构造签名各自拥有形参作用域，签名的形参只在签名内部可见。
例如 `run(owner: { read(rows: Input): void }, rows: Row[])` 中，函数体的 `rows` 只绑定外层数组参数。
同一文件的 `Api.Inner.run()` 从 SDK binder 选中的 `Api` 值开始，逐级查找显式导出，
按 `run` 的源码 token 绑定到函数声明。闭包内可使用这条路径，同名形参和私有成员会截断它。
跨文件的 `import * as api` 通过模块导出表解析 `api.run()`。
索引签名 `[key: string]: Item` 中的 `key` 只为索引命名，`table[key]` 中的 `key` 才读取值。
类型谓词 `item is Item` 的左侧读取形参，右侧查找类型。
对象字面量的普通键定义属性，简写和计算属性中的值表达式贡献引用。解构的属性名独立于局部绑定。
对变量声明中的解构，SDK 提供各绑定名的范围。CodeGraph 用这些名字处理遮蔽和类型传播，
初始化表达式产生的依赖归属外围声明。共享同一初始化表达式的绑定名不单独发布为 Variable 节点。
在 `const {label} = item` 和 `const {label: text} = item` 中，`label` 都是对 `item` 的属性读取，
前者同时声明局部变量 `label`，后者声明 `text`。
[函数参数和 `for…of` 声明](../../tests/cases/testdata/typescript/properties/binding-reads/)也按写出的键记录读取。
在 `jobs.map(({ owner: { name } }) => name)` 中，checker 先确定回调参数的类型，再按各层解构模式定位
`owner` 和 `name` 的声明。不同重载对回调参数类型有分歧时，不能凭其中一个签名选定来源。
纯类型签名、数组位置和 `...rest` 的局部名称不产生具名属性读取。

TS / TSX 的成员读写从接收者向前追溯参数、变量、属性与具名函数返回值的显式类型。
`this.job.run()` 可以沿当前类的实例字段、私有字段或构造器参数属性定位 `run`。
箭头函数保留外围 `this`，普通嵌套函数建立新绑定，静态成员使用类值。
[接收者绑定](../compiler/analysis.md#接收者绑定)支持显式 `this` 形参、上下文签名和对象方法。
未合并的接口可以通过单个未遮蔽的 `Pick` 或 `Omit` 基类型继承过滤后的属性。
目前不推导 `ThisType<T>` 或 `call`、`apply`、`bind` 对接收者的影响。
普通构造器参数只提供局部绑定，带可见性或 `readonly` 等修饰符的参数同时声明类字段。

三元表达式和 `??` 两侧都有类型证据时，可以用共同类型或联合类型继续查找成员。若一侧为 `null` 或未遮蔽的 `undefined`，
另一侧可以提供类型。未知分支不会被当成空值。未遮蔽的 `InstanceType<typeof C>` 需要唯一的类值，
其中 `C` 可以来自已解析的动态导入解构。异步函数返回对象、数组或回调时，先解析注解或上下文签名，再解开外层 `Promise`。
简单赋值和逻辑赋值可从变量、形参和静态成员的声明获得[上下文类型](../compiler/analysis.md#上下文类型)。动态键和算术赋值不提供回调契约。[跨文件用例](../../tests/semantics/projected_receivers_test.go)同时检查 O1 与 O2。

类型名在注解所在的作用域绑定，可沿导入及转导出定位。SDK binder 将同一文件内的多个接口声明绑定到同一符号时，适配器按名称位置记录声明组，它们共同提供成员。
返回的匿名箭头函数也可以从参数注解推导接收者类型，例如 `(ctx: Context) => ctx.item.save()`。
没有显式注解的简单参数可从默认值表达式推导类型，例如 `function run(item = load())`。
显式注解即使无法解析也优先于默认值。默认值提供静态类型线索，不能证明调用者省略了实参。
[跨文件示例](../../tests/semantics/receiver_values_test.go)同时验证参数遮蔽和 Go 容器元素的读写位置。

支持 `const` 别名，也可沿函数、实例方法、静态方法和 getter 的显式返回类型继续查找成员。类型别名按定义位置展开，循环引用没有类型依据时停止。

JS / TS / TSX 的 checker 在调用点推导返回类型。返回值本身作为函数调用时，适配器还要沿[可达的返回表达式](../compiler/analysis.md#返回值来源)追踪实际函数。

JS / TS / TSX 对 `const` 函数别名沿初始化位置追踪，支持连续别名、值导入和转导出。
例如 `const load = fetchItem` 后的 `load()` 读取局部变量，同时以 `callable_binding` 为依据调用原函数，
精度最高为 `constrained`。同一函数内的静态成员读取、对象解构和嵌套属性按[读取位置](../compiler/analysis.md#属性中的函数值)
追踪来源。指向同一对象的稳定别名共享写入，已复制的函数保留复制时的目标。
对[跨函数调用](../compiler/analysis.md#跨函数值流)，所有已观察到的实参都必须有稳定来源。
[工厂返回的函数](../compiler/analysis.md#返回值来源)按调用点代入实参。这两类调用证据为 `speculative`。
未赋值的路径、未知写入、缺少来源的参数、纯类型导入和循环别名无法提供完整的函数目标证据。
[函数值绑定](../compiler/analysis.md#函数值绑定)说明调用点如何追踪值的来源。

TS / TSX 的 [控制流分析](../compiler/analysis.md#控制流与类型收窄)覆盖 `if`、三元表达式、`&&`、`||` 和 `??` 的短路路径，以及 `return` 和 `throw`。
`??` 与解构默认值的右侧只在需要时执行。它们的条件不能用作左侧的真值判断。
局部变量或参数通过 `instanceof` 检查后，可在匹配路径读取实例字段或调用方法。重新赋值会使旧类型证据失效。
依赖声明扩展标准库接口时，若构造器仍由标准库唯一提供，`instanceof` 的收窄依然有效。
例如依赖扩展了 `Error` 接口，`err instanceof Error` 分支内的 `err.message` 仍属于标准库。
若依赖同时声明同名构造器值，不能仅凭接口合并确认其来源。参见[构造器来源测试](../../semantics/typescript/tsgo/provider_test.go)。
在 `if (x instanceof Holder) { const h = x; h.job.Run() }` 中，`h` 继承该读取位置的类型。
若 `Holder.job` 的声明类型为 `Job`，[联合推导](../compiler/analysis.md#固定点求解)可沿字段或有返回注解的方法找到跨文件的 `Job.Run`。
未被遮蔽的 `Array.isArray(value)` 可将显式 `unknown` 收窄为 `unknown[]`。检查支持局部变量、参数和静态成员路径。
证据只对通过检查的路径生效。重新赋值会清除该变量的证据，成员写入会清除该根变量上的成员路径证据。
同名的块级变量独立追踪。`while`、`do … while`、`for`、`for … in` 和 `for … of` 支持循环回边与无标签的 `break`、`continue`。
带标签的语句、异常处理和延迟执行的函数体不继承路径证据。普通 JavaScript 也使用控制流和到达定义核对函数值与成员写入。
见[分支、函数候选与 JSX 用例](../../tests/semantics/typescript_flow_test.go)。

类名通过当前作用域、值导入或命名空间导入唯一定位到 Class 时，可以沿转导出和 `const` 别名查找静态成员。
类和实例各自查找成员，同一侧的直接声明才会遮蔽继承的同名成员。`import type` 和 `export type` 仅提供类型信息。
例如 `const item = await Factory.open()` 中，若静态方法 `open` 显式返回 `Promise<Item>`，
则 `item.save()` 可以关联到 `Item.save`。返回类型在方法声明处解析，整条推导的置信度最高为 `constrained`。

对 `Catalog<T>` 这样的泛型接收者，先按注解所在作用域定位 Class 或 Interface，再查找实例成员。
例如 `open()` 返回 `Catalog<T[number]>`，可以记录 `open().find()` 对 `Catalog.find` 的依赖，
这条路径的置信度最高为 `constrained`。成员有独立的显式类型时可以继续追踪。
若 `find()` 返回类的类型参数 `T`，只有能从接收者取得明确实参时才能继续。这里的 `T[number]`
依赖函数调用时的类型推导，分析到 `find()` 为止。

对于 `interface Box<T> { item: T }` 和 `type Result = Box<Row>`，读取 `result.item.title`
会先定位 `Box.item`，再按形参位置取出 `Row`，在书写 `Box<Row>` 的文件内解析它，最后绑定到
`Row.title`。即使使用方没有导入 `Row`，这次读取仍能为文件和目录依赖提供证据。
类和接口的实例字段、属性、getter 及方法返回值共用这条规则。继承的成员沿唯一的 `extends` 链逐层替换实参，支持中间类型调整形参顺序。
数组、Promise 等外层结构按顺序保留，推导结果最高为 `constrained`。
显式调用 `create<Row>(value)`、泛型方法和别名链使用同一套[形参替换](../compiler/analysis.md#泛型实例化)。
方法自身的类型参数优先绑定自己的显式实参。参数仍未确定时，仅停止依赖该参数的推导。
TypeScript 和 TSX 的 `T extends Entity` 为成员访问提供[类型参数上界](../compiler/analysis.md#泛型上界与成员查找)。
可调用声明优先复用 SDK 签名，类、接口等声明从类型参数的 `constraint` 提取同一种事实。
`T = Entity` 只声明默认值。无上界的类型参数自身不提供成员，`T & Entity` 仍可使用 `Entity` 的成员。

省略类型实参时，TypeScript 和 TSX 支持从位置确定的值实参做[泛型实参推导](../compiler/analysis.md#泛型实参推导)。
支持直接形参 `T`、数组、Promise、可迭代层、元组槽位和身份一致的泛型应用，如 `Box<T[]>` 和 `Map<K, T>`。
对象类型字面量、其别名和具名接口可通过属性提供约束，如 `{ choices: readonly T[] }`。支持嵌套属性和简写实参。
数组元素、属性和非泛型回调的返回类型可以组合推导。例如 `readonly { load: () => Promise<T[]> }[]`。
具名接口也可通过唯一的非泛型方法签名 `load(): Promise<T[]>` 提供相同的返回约束。
回调的形参直接使用同一类型参数时，优先从独立来源推导该参数。见[跨文件用例](../../tests/semantics/type_arguments_test.go)。
checker 在调用位置推导签名的类型实参。接口有基类型时，直接声明的属性仍能提供约束。
例如 `Extended<T> extends Box<T>` 自身声明了 `item: T`，传入 `{item: row}` 时可以由 `row` 推导 `T`。
同一类型参数从不同的类实参获得冲突证据时，即使结构兼容也不足以确定唯一的方法实现。
从第一个展开实参开始停止位置匹配。当前不从回调函数体猜测类型参数。

[泛型默认实参](../compiler/analysis.md#泛型默认实参)适用于类型别名、接口、类、函数和方法。
`Box<T = Row>` 可以省略全部类型实参，`Task<T, U = T>` 可以写成 `Task<Row>`。
函数调用还会区分未传入的可选参数与已经传入但类型未知的值。无注解的内联回调可以从默认类型获得上下文。
剩余参数和带注解的回调也能提供实参约束。例如对 `first<T = Row>(...items: T[]): T`，
`first(new Other())` 的结果是 `Other`。若传入的值类型未知，不能直接采用默认值。
见[默认实参用例](../../tests/semantics/typescript_instantiation_test.go)。
类的直接构造器也按上述规则从值实参推导类的类型参数。显式类型实参优先，省略的槽位可使用默认类型。
重载构造器和继承自基类的构造器暂不参与实参推导。

枚举在值位置暴露具名常量。例如 `State.Ready` 可以通过导入别名、模块命名空间或
`const` 别名定位到 `Ready` 的声明。只记录读取，不推断反向数字索引、计算键、写入或调用。
仅有类型导入、枚举实例或被遮蔽的值名都不能证明这条依赖。
在类型位置，`State.Ready`、`lib.State.Ready` 和 `typeof State.Ready` 可经类型专用导入和转导出
直接指向枚举常量，记录为 `uses_type`。`e: typeof State` 表示枚举对象，允许读取 `e.Ready`。

泛型别名也可以提供与类型参数无关的成员。例如 `type View<T> = Job<T>` 保留 `Job.run` 的签名。
若 `run(ctx: Context, value: T)` 采用对象字面量实现，可以从接口推导 `ctx` 的类型及后续成员依赖，
精度最高为 `constrained`。`View<Row>` 还可以将 `Row` 传递给 `value`，`View<T>` 中未确定的 `T` 则继续保留。

### 直接类型别名

`type A = model.Entry` 把[直接别名](../../tests/cases/testdata/typescript/types/direct-alias/)标记放在 `Entry` 上，
`model` 仅用于限定路径。通过 `import type { Entry as Imported }` 引入的 `Imported` 也沿用导入绑定的声明目标。
`type A = Box<Entry>` 需要保留实参，`type Choice = A | B` 需要保留各分支，因此都不向其中某一个名字发出
[`aliases` 边](../compiler/analysis.md#直接类型别名)。类型参数同样不能回退到外层的同名声明。

### 泛型别名的成员

在[泛型成员案例](../../tests/cases/testdata/typescript/properties/generic-members/)中，
`Job<T> = Omit<JobSpec<T>, "prepare">` 的键集合已经确定。即使 `T` 未知，`job.name` 和 `job.run()`
也能指向 `JobSpec` 中的声明，置信度为 `constrained`。`prepare` 已被排除，`run()` 的返回类型仍为 `T`。
对于 `Result<T> = Metadata & (Success<T> | Failure)`，只要所有分支指向同一声明，
就能定位 `Metadata` 的共有字段，包括可选字段。

Frontend 通过 SDK 的 `MappedType.ResolveComponents` 检查映射类型的键约束和 `as` 子句。
联合和交叉类型中的每个映射分支都要满足检查。若 `Pick<JobSpec<T>, K>` 的 `K` 仍是未确定的类型参数，
即使 `K extends keyof JobSpec<T>`，也无法证明 `name` 一定保留。别名、转义字面量和局部同名声明由 checker 解析。

### 被调用成员的声明

`runner.setup?.()` 先读取 `setup`，再根据它的值决定是否调用。[可选成员案例](../../tests/cases/testdata/typescript/calls/optional-members/)
同时覆盖方法签名 `setup?(): void` 和函数属性 `notify?: () => void`。两者都能为成员名提供 `constrained` 的
`reads` 边。只有 `any` 接收者时，仓内同名成员无法提供这种证据。

[成员查询](../../internal/compiler/analysis/inference/queries.go)保留 `CallTargetUse` 角色。
默认 checker 在[查找属性声明](../../internal/frontend/ecmascript/tsprogram/tscall_properties.go)时按读取核对这个位置。
结果写入 `PropertyReferences`，与分派使用的 `Selections` 分开。
若只有可选声明，调用保留 `dynamic_call` 分析备注。只有独立证据能确定调用目标时才生成 `calls`。

[判空后调用方法](../../tests/cases/testdata/typescript/calls/guarded-method/)时，赋值和判空可能在同一条语句中完成。
例如 `if (!(connection = await connect())) return` 之后，checker 确认 `connection` 的类型是返回值排除空值后的 `Connection`。
当所有可达来源和读取位置指向同一方法签名时，`connection.close()` 中的 `close` 绑定到 `Connection.close`。
具体实现仍然未知，图中保留 `dynamic_call`。

[接收者被重新赋值](../../tests/cases/testdata/typescript/calls/optional-members/app/main.ts)时，
`active.notify?.()` 可能读到初始对象，也可能读到展开复制的对象。Compiler 提供到达此处的各个赋值来源，
Frontend 逐一查询成员声明，再用 `GetPropertyOfType` 核对调用位置的接收者类型。
如果每条路径和该位置都指向同一个方法签名或函数属性签名，`notify` 可以保留一条 `constrained` 的 `reads`。
两个接口即使结构相容，同名属性也可能有不同的声明位置。此时不能用 checker 在汇合点选出的单一类型代替各条路径的证据。

### 类型断言与上下文

TS 适配器把下列表达式降为[表达式类型](../compiler/analysis.md#表达式类型)和上下文约束。

| 写法 | 能够提供的证据 |
|---|---|
| `value as T` | 以 `T` 为结果。TS 文件还支持 `<T>value`。`import("./model").Box<Row>` 的导出名在目标模块解析，实参在使用处解析。 |
| `value satisfies T` | 保留原表达式的类型。内联函数和对象的直接回调成员可使用 `T` 作为上下文，直接书写的固定元组约束保留数组元素的位置。 |
| `value as const` | 在字面量内部保留普通字符串、布尔值和非负安全整数的精确信息，可用于静态键、下标和判别标签。无展开的稠密数组保留固定位置。引用已有值时沿用它的原类型。 |

上述分析不校验断言是否成立，也不检查只读写入。带展开的数组继续按数组元素规则分析。
未被遮蔽的 `Partial<T>` 和 `Required<T>` 调整对象成员的[可选性](../compiler/analysis.md#成员可选性)，可与 `Pick`、`Omit` 和泛型别名组合。
只调整当前对象的直接成员，不递归改变成员值的内部结构。暂不展开任意映射类型或改写容器层。

### 类型表达式

TypeScript 和 TSX 将索引访问和未被遮蔽的工具类型映射为[共享类型运算](../compiler/analysis.md#类型求值)。
局部声明、导入和同名类型参数优先。嵌套运算保留书写顺序，推导结果的置信度最高为 `constrained`。

| 源码 | 支持范围 |
|---|---|
| `T["field"]` | 按无转义字符串字面量选择成员。方法保留签名，属性和 getter 提供成员类型。 |
| `T[0]`、`T[number]` | 按非负十进制整数选择元组槽位或数组元素。`number` 选择数组元素或合并元组的全部槽位。 |
| `Pick<T, K>`、`Omit<T, K>` | 在同一应用位置求出 `T` 和 `K`，按完整的键集合保留或排除成员。 |
| `T extends U ? X : Y` | [条件求值](../compiler/analysis.md#条件类型求值)支持标量和确定存在的标量字段，包括目标字段可选的情况。被检查项为直接形参时对联合分配，单元素元组 `[T] extends [U]` 整体比较。只读取选中分支。 |
| `Extract<T, U>`、`Exclude<T, U>` | 按 `U` [筛选 `T` 的分支](../compiler/analysis.md#联合类型筛选)。支持字符串、数字、字面量及由这些类型组成的字段条件。 |
| `Parameters<F>` | 从具名函数、方法或函数类型取得有序参数元组。未知参数保留位置。 |
| `ReturnType<F>` | 获取签名结果或已有返回值分析能证明的函数结果。 |
| `Awaited<T>` | 解开连续的 Promise 和 PromiseLike 层，对联合类型分别求值。数组内部的 Promise 层保留。 |
| `NonNullable<T>` | 延续成员查找对 `null` 和 `undefined` 的处理。此结果不能证明运行时值一定存在。 |

条件类型暂不支持 `infer` 模式匹配或完整的结构可赋值性检查。显式 `never` 和互斥的必选判别字段按[空类型规则](../compiler/analysis.md#类型归约)处理。
项目 checker 使用内嵌的 ES2023 声明和显式提供的依赖求值。仅凭迭代能力无法推导 `T[number]`。

### 联合与交叉类型

TypeScript 和 TSX 的成员选择先解析完整的接收者类型，再按操作检查各分支。

| 接收者 | 成员规则 |
|---|---|
| `A & B` | 收集提供该操作的组成类型的声明。例如 `Client & { close(): void }` 可同时访问 `Client` 的成员和 `close`。 |
| `A \| B` | 所有分支都必须支持本次操作。只有一方声明的成员需进一步收窄才能使用。 |

若 checker 将读取唯一定位到显式声明的[可选属性](../../tests/semantics/typescript_objects_test.go)，
`options.label` 和 `options["label"]` 可产生 `constrained` 的 `reads`。
例如 [Job 和 Task](../../tests/cases/testdata/typescript/properties/optional-origin/) 分别通过交叉类型引入同一份 `Options.label`，
因此从 `Job` 或 `Job | Task` 读取 `label` 都能找到该声明。JavaScript 读取 TypeScript 导出的对象时沿用此规则。

对[可选字段](../../tests/cases/testdata/typescript/properties/optional-origin/)，`job.label = "done"` 和 `job["label"] = "done"` 可以产生 `constrained` 的 `writes`。
默认 checker 须在非联合接收者上定位到唯一可写的仓内字段。读写共用声明定位规则，写入还要核对字段和右值的类型。
例如 `job.notify = fn` 允许把签名兼容的函数写入回调字段。`job.start = fn` 可以替换可选方法 `start?(id: number): void`。
可选方法需要唯一、可写的签名和类型兼容的右值。签名本身不能确定调用时安装了哪个函数。

对 `this.#label`，checker 先按访问位置的词法作用域确定私有标识符，再核对接收者类型。
其他类的同名私有字段和字符串键 `"#label"` 各有独立的声明身份。

[逻辑赋值](../../tests/cases/testdata/typescript/properties/optional-origin/)先读取旧值，再决定是否写入。
`??=` 在旧值为空值时写入，`||=` 在旧值为假值时写入，`&&=` 在旧值为真值时写入。
SDK 的 `IsLogicalOrCoalescingAssignmentOperator` 识别这三种运算符。写入分支都直接保存右值，
因此 Frontend 可以复用普通赋值的类型检查。检查通过后，Compiler 在同一位置记录 `reads` 和 `writes`，
两条边都指向该字段。算术复合赋值需要另外判断运算结果的类型。
只读字段、类型不兼容的赋值以及显式的 `any` 或 `unknown` 保留写入缺口。

例如 [Connection.client](../../tests/cases/testdata/typescript/properties/optional-origin/model/connection.ts) 声明在仓内，
字段类型却来自未提供声明的依赖。在[赋值位置](../../tests/cases/testdata/typescript/properties/optional-origin/app/connect.ts)，
checker 可能用错误恢复类型表示字段或右值。此时仍可记录对该声明的写入，类型恢复本身不能证明第三方来源、赋值兼容性或调用目标。
补入声明后，checker 重新检查类型是否兼容。`PropertyReferences` 只供引用绑定，后续读取和分派独立取证。

映射类型中的可选属性也能保留字段来源。例如在 `Partial<Job>` 上读取 `label`，或在
`Readonly<Partial<Pick<Job, "size">>>` 上读取原本必选的 `size`，checker 必须将映射属性和原始符号
关联到同一个字段声明。仓内字段产生 `constrained` 的 `reads`，依赖声明只提供外部来源。
不同声明提供同名属性、键被重命名或键范围仍未确定时，不据此选择目标。
例如 `Partial<Job>` 中的 `size` 可写，赋值时按映射后的字段类型检查。`Readonly<Partial<Job>>` 保留相同的声明来源，但只允许读取。

默认适配器可为 `x.id` 保留多个[普通属性来源](../../internal/frontend/ecmascript/tsprogram/tscall_properties.go)。
各分支的 `id` 都须是不可调用且可定位的仓内属性。对于[含可选字段的联合类型](../../tests/cases/testdata/typescript/properties/union-origin/)，
每个分支都显式声明了该字段时，读取会分别指向这些声明。按必选判别字段收窄后，只保留选中分支的声明。
缺少字段的分支不能靠其他分支的同名声明补齐。写入 `x.id = value` 还要求每个属性都必选、可写且能接受 `value`。
这些来源只用于 `reads` 和 `writes`。仅凭静态类型解析仓内方法调用时，checker 必须在使用点选中唯一的方法声明。
[对象类型字面量中的方法签名](../../tests/cases/testdata/typescript/calls/type-literal-method/)与接口方法遵循同一规则。
例如 `type ManagedJob = Job & { close(): void }` 中，若只有字面量声明了 `close`，
`job.close()` 的 `calls` 边指向这份签名，置信度为 `constrained`。同名重载缺少唯一声明时保留未知。
例如 `tag.value` 的两个分支各有自己的 `save` 时，`tag.value.save()` 缺少唯一目标。
[按判别字段收窄](../../tests/semantics/checker_projection_test.go)后可以指向所选分支的方法。
对于 `get().item?.save()`，如果返回值由 `{item: value}` 和 `{}` 两种字面量组成，
checker 为缺失分支补出的 `undefined` 没有独立的属性声明。`reads` 只指向真实的 `item` 键。
同理，显式参数 `box: Alias<T>` 的直接字段可以有确定的声明，字段类型 `T` 仍可能未知。

实际赋值可以提供比联合类型更具体的证据。例如局部变量在两个分支分别接收 `new A()` 和 `new B()`，
[到达定义](../compiler/analysis.md#到达定义)能区分这两个构造位置时，checker 分别核对两份方法声明和本次实参。
两条路径都成立才发布各自的目标，共用的继承方法只发布一次。参见[构造与分支用例](../../tests/semantics/tsflow_test.go)。

联合类型中的 `null` 和 `undefined` 沿用可空访问规则。例如 `current()` 返回
`Catalog | undefined` 时，`current()?.find()` 可以依赖 `Catalog.find`。
其他分支必须全部解析，`A | Missing | null` 不能仅凭 `A` 确定目标。
同名成员按读取、写入和方法调用分别选择。读取或传递方法产生 `reads`，通过可追踪的别名调用该方法才产生对应的 `calls`。
TS / TSX 中，局部变量或参数上的普通类方法和接口方法可以重新赋值。写入保留声明位置，
后续调用需要独立的[函数值证据](../compiler/analysis.md#属性中的函数值)。赋值给 setter 仍按访问器处理。
TS / TSX 的[方法值与调用签名](../compiler/analysis.md#方法值与调用签名)保留接收者类型实参，支持直接复制、解构和跨文件导出。
函数类型的参数、属性和 getter 返回值可以提供回调上下文和调用结果。单凭签名无法确定实际被调用的声明。
分支汇合时，先按各自的接收者和调用点实例化签名，再合并所有已知的返回结果。某条路径缺少结果时，整个调用结果保持未知。
调用目标按声明去重。任一路径缺少目标时，不发布部分候选。默认参数的初始化表达式只提供类型信息。

例如 `Box<T>` 有成员 `item: T`，`x` 的类型为 `Box<A> | Box<B>`。
`x.item` 只依赖一份 `Box.item` 声明，下一次查找仍使用 `A | B`。
若组成类型都有数组或 Promise 外层，先按顺序取元素或等待结果，再在对应的组成类型上查找。
成员返回类型缺乏证据时，保留已确定的成员依赖，在下一跳停止。

### 联合类型的条件收窄

TS / TSX 使用 checker 在读取位置保留的分支。例如 `A.kind` 为 `"a"`，`B.kind` 为 `"b" | "c"` 时，
`if (x.kind === "b" || x.kind === "c") return` 之后，TypeScript Go SDK v7.1.2 仍保留 `A | B`。
将 `"b"` 和 `"c"` 分成两个独立的联合分支时，checker 可以逐个排除它们，留下 `A`。
[判别字段用例](../../tests/semantics/typescript_flow_test.go)分别检查这两种声明。

[可变局部变量](../../tests/cases/testdata/typescript/properties/narrowed-fields/app/main.ts)的每次赋值都可能给出整个联合类型。
例如 `entry` 先后取自 `entries[0]` 和 `entries[1]`，两次赋值的类型都是 `Draft | Published`。
Compiler 提供可以到达使用位置的赋值，Frontend 用 `GetTypeAtLocation` 核对每个来源去掉空值后是否仍是同一联合类型。
如果 `entry.kind === "draft"` 后 checker 选中了 `Draft`，且 `text` 只有一个声明来源，
`entry.text += "!"` 就能记录对 `Draft.text` 的读取和写入。复合赋值按运算结果检查写入类型。
未知赋值、开放索引、缺失基类和判别字段被改写都会阻止这条推导。字段声明只供绑定使用，不能证明方法分派。

先前对可选字段的检查可能不足以区分分支。紧接着一次必选标签的严格相等检查，
若真分支的字段读取能定位到唯一声明，可独立采用这次收窄。期间仍检查判别字段的写入。

`super(...)` 在 AST 中是调用表达式，传入的回调参数类型来自基类的构造签名。
适配器通过 `GetConstructSignatures` 核对唯一签名及实参与形参的兼容性。
例如 `Preview extends View<Entry>` 中，回调参数的上下文类型是 `Entry`，分支内仍由 checker 收窄。

对[可空接收者](../../tests/cases/testdata/typescript/properties/nullable-receiver/)，
`ticket: Ticket | null | undefined` 经过 `if (!ticket?.seat) return` 后，checker 在读取位置只保留 `Ticket`。
即使 `seat` 是可选属性，`ticket.zone` 和 `ticket["seat"]` 也能指向 `Ticket` 中的声明。
若条件允许接收者为空，或后续写入使原先的收窄失效，则不能沿用该结论。
当去掉空值后仍有多个对象类型时，[可选标签](../../tests/semantics/typescript_filtering_test.go)无法单独证明某一分支。

[闭包和外层函数共享局部变量](../../tests/cases/testdata/typescript/properties/declared-captures/)时，
另一处赋值可能改变读取到的值。对于显式标注的 `let current: Result | null`，
如果 checker 沿读取路径只排除了空值，仍可按声明确定 `current.row.id` 引用的字段。
若 `Result` 是联合类型，所有非空分支必须共用同一处 `row` 声明。
读取 `current.outcome.reason` 时，若 checker 已选定失败分支，且只有该分支声明了必选的 `reason`，就能确定字段来源。
若其他分支也声明了 `reason`，还要核对 SDK 控制流。在同一函数的连续赋值中找到 `current = input`，
然后检查 `current.outcome.kind === "failed"`，真分支紧接着读取的 `reason` 才能沿这条路径指向失败分支。
遇到索引签名、缺失基类或中间写入时，保留不确定性。
这条规则仅适用于读取，写入和方法调用仍需各自的证据。

检查[闭包写入](../../tests/cases/testdata/typescript/properties/captured-writes/)时，Adapter 先按文件收集赋值和删除操作。
第一次需要检查写入时，按 checker 识别的根变量建立索引。例如 `entry.kind` 和 `entry[key]` 的根都是 `entry`，
另一个函数的同名参数有独立身份。`const copy = entry` 可能让 `copy.kind` 修改同一个对象，
因此保留这类写入，再沿别名链核对属性路径与闭包执行位置。私有字段仍按声明检查所有可能的接收者。
索引只服务于本次 Program，构建索引和核对候选写入都计入类型分析预算。

在[互斥字段案例](../../tests/cases/testdata/typescript/properties/exclusive-fields/)中，
`picture` 在一个分支上必选，另一个分支显式声明 `picture?: never`。
当 checker 已选定两个分支中的一个，适配器可沿 `const text = page.text` 继续定位 `text.body` 的声明。
普通可选字段不提供这种互斥证据。分支选择来自 checker，字段读取本身不能证明方法调用目标。

[重复读取可选字段的案例](../../tests/cases/testdata/typescript/properties/variant-field/)先用必选标签 `entry.kind` 选定 `Detail`。
在 `entry["note"] ? [entry.note] : []` 中，checker 在条件和分支中都给出同一个 `Detail`。
即使 `note` 可选，两处读取也都指向 `Detail.note`。
检查 `entry.note` 前后若始终是同一分支，`entry.author` 也可指向 `Detail.author`。这条规则只确定属性声明，不证明属性值可调用。

[字段存在性检查](../../tests/cases/testdata/typescript/properties/field-presence/)中，先前对 `value.output` 的检查无法证明 `value.reason` 的来源。
但在 `"reason" in value ? value.reason : undefined` 的真分支里，检查和读取访问同一对象的同一字段。
当联合类型的分支已知，且所有声明了该字段的分支均指向 checker 选中的同一声明时，可以绑定这次读取。
索引签名需要覆盖被检查的键才会造成歧义。例如 `"output" in value` 中，数组的数字索引不能提供 `output`。
数字字符串键仍可能落在数字索引中。开放字符串索引、不同的声明或对其他字段的检查都无法提供这项证据。

[循环中的字段读取](../../tests/cases/testdata/typescript/properties/iteration-binding/)还要区分每次迭代的绑定。
`for (const item of items)` 每一轮都初始化新的 `item`。沿 SDK 控制流回溯时，在这个声明处停止，
避免把上一轮的可选链当成本轮的判别条件。当前迭代仍检查通过别名对判别字段的写入。
必选标签可以将联合类型收窄到多个分支。若检查 `item.source?.key` 前后 checker 给出的接收者类型相同，
后续读取仍可指向这些分支共享的字段声明。可选字段本身不能据此排除其他分支。

以下保留历史设计和回归目标。

直接调用有显式类型谓词的函数时，成功路径可以按被测试的形参位置收窄局部变量或参数。
例如 `if (!isRow(x)) continue` 之后，当前迭代中的 `x` 具有谓词在声明处指定的类型。
直接分支、短路运算和条件表达式共用此规则。需要唯一的调用目标，实参不能展开，
被测试值之后的实参必须能排除改写。失败路径不推断补集，泛型谓词和方法调用暂不参与。

独立调用语句还可以使用非泛型函数声明的断言签名。对于 `asserts value is Row`，
`check(x)` 正常返回后可将未知或解码得到的 `x` 收窄到声明处的 `Row`，已有的具体字段和方法仍按原来源解析。
对于 `asserts condition`，`ensure(isRow(x))` 正常返回后可使用 `isRow(x)` 为真的条件，
也支持单个 `typeof`、`instanceof` 等已有测试。普通布尔函数的返回值若被丢弃，不产生证明。
可选调用、经局部变量间接调用、跳过检查或捕获异常后继续的路径均不能单独证明断言成立。
见[跨文件用例](../../tests/semantics/typescript_flow_test.go)。

`typeof` 与固定字符串的相等、不等比较支持两种操作数顺序，也支持 `switch (typeof x)`。
适配器把 `"object"` 映射为普通对象、数组和 `null`，
把 `"function"` 单独处理。其余有效标签为 `"string"`、`"number"`、`"boolean"`、`"bigint"`、`"symbol"` 和 `"undefined"`。
`Array.isArray` 只允许数组。以上规则与空值检查共享[运行时类别](../compiler/analysis.md#运行时类型检查)。
动态标签不能提供类别证明。检查 `typeof x.item` 约束该路径的值，不推断整个对象的身份。

在同一执行体内，未标注类型的 `const` 可以保存单个测试，例如 `const other = x.kind !== "a"`。
`if (other) return` 后仍可用 `x.kind === "a"` 收窄。支持连续别名、取反、真值、属性存在性、
字面量比较、空值、`typeof` 和 `Array.isArray` 检查。可变绑定、带类型标注的别名、复合逻辑表达式
以及 `instanceof` 和自定义类型谓词的结果暂不作为条件别名传播。写入和汇合遵守[路径条件规则](../compiler/analysis.md#控制流与类型收窄)。

判别联合类型可以沿控制流收窄。例如 `Item = A | B`，其中 `A.kind` 为 `"a"`，
`B.kind` 为 `"b" | "c"`。比较 `x.kind === "a"` 时仍读取两份声明。
若不相等就返回，后续的 `x.onlyA` 只依赖 `A.onlyA`。排除 `"b"` 时仍须保留可能取 `"c"` 的 `B`。
在 `x.kind === "b" || x.kind === "c"` 的真分支中，两个允许值都指向 `B`，可以定位 `B.onlyB`。
若右侧换成无关条件，`A` 也可能到达该分支。

支持局部变量或参数上的静态成员路径、`===` 和 `!==`，可比较普通字符串、布尔值和十进制非负安全整数。
只有必选成员的完整字面量集合能排除分支。标签类型可以来自跨文件别名、显式泛型实参或继承成员。
例如 `Tag<"ok"> & { row: Row }` 中的 `kind` 声明在 `Tag<K>` 上，比较时按该分支的 `K` 取值。
`Extract<Modes, "read">` 和 `Exclude<Modes, "write">` 作为判别字段类型时，
只有两侧都能由显式注解和类型实参确定为完整字面量集合，才会在收窄前求值。
可选字段、开放类型、含 `null` 或 `undefined` 的标签及宽松相等不提供这份证明。

带联合类型注解的局部变量接收对象字面量时，初始化或赋值也可以提供判别字段。
例如 `let e: Entry = {kind:"data", value:"a"}` 中，后续 `e.value` 指向 `Entry` 对应分支的属性声明。
只有最后一次展开或未知键之后的显式属性才提供标签，同名属性取最后一次写入。
标签可以是受支持的字面量或能绑定到字面量的枚举成员。重新赋值、成员写入和路径汇合按相同的控制流规则更新证据。

`switch` 只求值一次选择表达式。
直接比较 `x.kind === Kind.Ready` 和 `switch (x.kind)` 都可以使用跨文件的枚举成员。
类型位置允许只导入类型，比较和分派需要可见的值。只有唯一绑定且显式以受支持字面量初始化的成员
才提供标签。不同枚举成员可以有相同的运行时值，不能按成员名排除分支。
当所有 `case` 都能确定为字面量时，`switch (x.kind)` 按标签收窄当前分支。
`default` 可以写在中间，直接进入它的路径排除前后所有标签。没有 `default` 时保留未命中的出口，
即使当前类型看起来已被所有分支覆盖。遇到计算型标签时保留求值顺序和贯穿行为，暂停本次分派的标签收窄。

TS 和 TSX 的 `catch` 接收保护体抛出的所有异常，参数受本地作用域约束。
`finally` 在退出前执行，清理时发生的跳转可以替换待处理的返回或异常。详见[异常控制流](../compiler/analysis.md#异常控制流)。
见[分支、循环与跳转](../../tests/semantics/typescript_flow_test.go)及[跨文件返回值](../../tests/semantics/typescript_discriminants_test.go)。

`if (r.ok)` 产生 `Truthiness` 条件。对必选的布尔字面量标签，真路径排除 `false`，假路径排除 `true`。
宽泛的 `boolean`、可选成员及非布尔值保留可能性。取反、短路、提前退出都沿用共享的路径条件。

局部变量、参数和静态成员路径支持[空值收窄](../compiler/analysis.md#空值收窄)。
`if (item)` 的真分支排除两种空值。假分支还可能是 `false`、零或空字符串。
`item != null` 排除 `null` 和 `undefined`，`item !== null` 仍允许 `undefined`。
比较两侧可以交换，同名局部变量遮蔽全局 `undefined` 时不使用内建语义。
`if (item?.ready)` 能证明 `item` 存在，`if (item?.ready === undefined)` 则不能。
显式空值分支可以分别筛选。类型注解的 `Nullable` 标记合并记录两种空值，单一严格排除无法消除整个标记。

`"value" in r` 产生 `PropertyPresence` 条件。当至少一个已知分支声明了该属性时，
对成员列表完整的接口和对象类型，真路径排除未声明该属性的分支，
假路径排除必选该属性的分支。可选属性在两边都可能出现。
接口的继承链能完整解析时，`in` 和[条件类型](../compiler/analysis.md#联合类型筛选)都考虑继承属性。
同一符号的多个接口声明可以共同提供完整属性表。若基接口无法解析、存在继承环或开放索引，
[适配器](../../internal/frontend/ecmascript/tsprogram/guards.go)不能凭属性缺失排除该分支。
在 `Meta & (Success | Failure)` 中，若只有 `Success` 提供该属性，真路径保留 `Meta & Success`。
多个交叉项都可能提供该属性时，无法唯一确定来源。测试只接受静态字符串键，动态键不参与筛选。

复合类型产生的成员证据最高为 `constrained`。分析不检查完整的赋值兼容性。

### 局部值的来源

TS 和 TSX 中，无注解的 `let` 可通过初始化和后续简单赋值获得[局部值流](../compiler/analysis.md#局部值流)证据。
读取时沿可达写入追踪别名、构造、调用、`await` 和成员等已建模表达式。显式注解和上下文提供的声明类型优先。
解构声明引入新绑定，解构赋值可能覆盖已有值。数字自增、自减和算术赋值可以[保留数字类型](../compiler/analysis.md#表达式类型)。
`cache ??= load()` 的表达式结果合并缓存中已有的非空值和右侧结果。
例如 `const [, row] = await Promise.all([other(), cache ??= load()])` 中，`row` 对应第二个输入位置。
若缓存和新值的 Promise 载荷来自两个结构相容的类，checker 可能只保留其中一个类型。
[适配器](../../internal/frontend/ecmascript/tsprogram/tuple_sources.go)分别核对缓存的非空值和新写入的值，
两者都能证明 `row` 上的方法调用时，才保留各自的目标。
这里保留表达式的结果类型，后续独立读取仍遵循局部写入规则。
其他复合赋值、跨函数改写和 `var` 提升不提供这项推导。
局部写入不证明其他模块读取可变导出时的值。

赋值时接收者可能为空，读取字段时若 checker 已将标识符收窄到该来源的非空类型，可以沿用非空分支的成员声明。
判空分支和非空断言 `!` 都可以提供该类型。依赖这种收窄或沿赋值来源读取可选成员时，
所有可达来源必须指向同一声明。读取证据不能证明可选方法一定存在或被调用。

[嵌套字段读取](../../tests/cases/testdata/typescript/properties/nested-field/)可以单独保留字段声明。
例如 `copy.message?.text` 中，展开复制可能让分析无法确定当前的 `message` 对象。
当对象字段或字符串索引声明的类型与读取处类型去掉空值后一致，且 `text` 有唯一字段声明时，
Frontend 通过 `PropertyReferences` 提供读取证据。如果有条件赋值，还要逐一核对原字段和可达写入的非空类型。
这条证据只用于引用绑定。方法分派、写入和下一跳的值推导仍需独立证据。

[对象展开更新](../../tests/cases/testdata/typescript/properties/spread-update/)展示了字段声明和字段值的区别。
`entry` 排除空值后，某个分支执行 `entry = { ...entry, labels: selected }`。
原值和新对象都可能到达 `entry.labels`。checker 核对每次更新的赋值上下文、新对象的可赋值性和访问位置的类型。
展开和赋值指向同一个局部变量时，显式写入的可选字段 `note` 也能绑定到 `Entry.note`。

[回调中的展开更新](../../tests/cases/testdata/typescript/properties/mapped-update/)也可能保留原字段。
当回调返回 `row` 或 `{ ...row, id: value }`，两者结构等价时，checker 约简联合类型可能只保留字面量的键。
Frontend 按需读取 Semantic Graph 的[函数返回摘要](../ir/README.md#函数返回摘要)，检查更新和原参数是否都能从同一类型分支返回。
两种类型必须能相互赋值，且没有其他返回值提供同名字段。此时读取指向原字段，字面量键仍是值来源。
若只有不含 `id` 的分支返回原参数，或 `finally` 覆盖了原返回，则保留 checker 给出的目标。

若 `entry` 的类型是 `Entry | undefined`，空值分支可以用 `entry = { labels: [] }` 初始化它。
此时只有新对象可达，`entry.labels` 仍引用 `Entry.labels`，字面量的 `labels` 提供当前值。
分支汇合后，必选字段仍可沿用该声明。写入还需核对字段可写且右值可赋给它。
每条路径保留自己的值来源。展开其他对象、写入 `any` 或类型不兼容时，不能据此合并声明。

箭头函数和函数表达式可以在创建处建立[闭包捕获](../compiler/analysis.md#闭包捕获)事实，嵌套闭包沿词法作用域找到存储所属的函数。
提升的函数声明不能用声明所在位置推断创建时的值。参数默认值、解构赋值和循环目标都可能改写外层绑定。
`for (const [k, v] of items)` 每轮引入新绑定，保留无关的外层写入。`for ([k, v] of items)` 会覆盖已有绑定。
[闭包读取循环变量或解构参数](../../tests/cases/testdata/typescript/properties/captured-receivers/)时，
若绑定没有被改写，即使没有独立的初始化表达式，也可以使用 checker 提供的接收者类型。

[闭包读取对象解构得到的 `const` 绑定](../../tests/cases/testdata/typescript/properties/destructured-receivers/)时，
`const { meter: requests } = ctx` 在解构处读取一次 `ctx.meter`。此前的写入可以决定 `requests` 的值，
此后替换 `ctx.meter` 不会改变这个绑定。闭包内的 `requests.add(1)` 可以用 checker 在使用处给出的成员声明。
这条规则同样适用于简写绑定。它只固定局部绑定，对象本身的属性仍可写，`let` 的重新赋值仍需分析到达定义。

### 跨模块的值类型

TS 和 TSX 的 `const` 声明在公共图中仍为 Variable。绑定不能重新赋值，因此导入方可以读取
[声明类型](../compiler/analysis.md#声明类型)。对象的属性仍可修改，`client.label = value` 可以产生写入依赖。
具名、默认、重命名、转导出、命名空间的静态成员和已绑定的动态导入解构都可以指向同一个声明。
[等待动态导入后直接访问成员](javascript.md#模块绑定)时，`(await import("./api")).run` 只查值导出。
若 `api` 通过 `export type { run }` 转导出函数，运行时无法据此读取或调用它。
类型位置的 `import("./api").Token` 仍可引用接口等纯类型声明。

显式注解优先。缺少注解时可沿已支持的初始化表达式推导，例如不可变别名、构造调用和工厂函数结果。
调用方的同名类型不会改变注解含义。导入的 `let` 和 `var`、仅类型导入、歧义出口和缺失的目标不提供此项证据。
只消费本轮材料中的声明，包清单用于模块定位。

### 对象字面量

TypeScript 和 TSX 将对象表达式交给[结构类型的成员查找](../compiler/analysis.md#对象字面量)。
`{ item: row }` 保留右侧表达式，`{ row }` 按书写处的词法绑定读取 `row`。
两种写法都保留属性键的位置，后续读写指向该键。只有属性读取证据时，`obj.fn()` 仍需独立解析调用目标。
支持嵌套对象、普通标识符键、无转义的字符串键和已有方法声明。
表达式可以通过返回值、解构、数组回调和泛型实例化继续传播。显式类型注解优先。

直接参与同一次类型推导的对象字面量可通过[属性拓宽](../compiler/analysis.md#缺失属性与类型拓宽)共享可选键。
可选链 `?.` 的接收者、`??` 左侧继续贡献的值、非空断言 `!` 和 `NonNullable<T>` 共享排除空值的运算。
例如 `const x = flag ? {item: row} : {}` 中，`x.item?.save()` 沿存在的属性继续查找。
[语义用例](../../tests/semantics/typescript_objects_test.go)同时检查属性位置、调用位置和跨文件依赖。

展开按源码顺序覆盖。可以沿对象字面量、成员集合完整的接口和内联对象类型查找。
计算键、未知展开或同名可选属性可能遮蔽此前的写入，但不会影响后续的直接写入。
直接推导的对象字面量分支可以只在部分路径上提供该属性，展开源为 `null` 或 `undefined` 时也不写入属性。
例如 `{item: first, ...(flag ? {item: second} : {})}` 的 `item` 可来自两处。
若将空对象改为 `{item: undefined}`，则早先的 `first` 一定被覆盖。
其余联合类型仍要求各分支一致地提供或缺少该属性。
默认适配器按[读取位置](../compiler/analysis.md#属性中的函数值)追踪稳定别名上的写入，展开时按当时的值复制属性。
动态键、未知展开和无法确定执行顺序的写入可能使来源失效。

### 其他接收者类型

显式构造实参随实例传递，`new Repo<Row>()` 的成员可以在 `Row` 的绑定下继续实例化。
对于 `const store = new Store()` 和类中的 `readonly store = new Store()`，在初始化位置解析构造器。
只有唯一定位到 Class 时，才沿实例类型继续查找成员，置信度最高为 `constrained`。
例如其他文件里的 `session.store.list()` 可以据此关联到 `Store.list`。
显式类型注解优先，即使注解暂时无法解析，也不使用初始化表达式覆盖它。
公开或受保护的可变字段以及静态字段不通过初始化值推导实例成员。只读实例字段也保留 `new Map` 和 `new Set` 的构造位置。
构造函数直接改写字段时，初始值无法证明后续读取的类型。写入 `this.#name` 只影响该私有字段，
写入无法确定键名的 `this[key]` 会让其他只读字段的初始值也失去证明力。

类内读取[可变私有实例字段](../../tests/cases/testdata/typescript/properties/private-receivers/)时，成员声明可以在实例替换后保持稳定。
例如 `#archive = new Queue<string>()` 重置为同类的新实例后，`this.#archive.add(value)` 仍可指向 `Queue.add`，
置信度为 `constrained`。Frontend 按字段声明核对当前文件内的写入。初始化和每次赋值都要能定位到同一个类的构造，
且新实例的类型必须能赋给初始类型。仅结构相同、来源不明或删除字段时放弃推导。
动态键写入可能覆盖 TypeScript 的 `private` 属性，无法访问 ECMAScript 的 `#` 私有槽。

字段的类型只能说明成员在哪里声明。[方法被覆盖](../../tests/cases/testdata/typescript/calls/instance-fields/)时，
`this.item.run = replacement` 仍写入 `Item.run` 对应的属性，随后在同一对象上的调用改为指向 `replacement`。
对直接用 `new` 初始化的实例字段，Frontend 在每个实例方法内记录对象来源，箭头函数沿用外围的 `this`。
按需初始化的字段（如 `this.lazy ??= new Item()`）仍由 checker 在读取位置判断类型。

参数、属性和返回值中的内联对象类型以定义文件和语法范围区分，只有直接成员参与查找。
按外层到内层记录数组（包括 `readonly`、`Array`、`ReadonlyArray`）和 `Promise`、`PromiseLike`。
例如 `Promise<Item[]>` 先 `await` 再取下标，`Promise<Item>[]` 则先取下标再 `await`。
同名声明或泛型形参遮蔽内建容器名时，停止这条推导。

### 索引签名

TS 与 TSX 支持内联对象和无继承、未合并接口中的 `[key: string]: T` 或 `[key: number]: T`。
未被遮蔽的 `Record<string, T>`、`Record<number, T>` 与完整的字符串字面量键集合也会生成[索引签名](../compiler/analysis.md#索引签名)。
`Readonly` 可以保留内部类型。`Record<"a" | "b", Row>` 可通过 `.a`、`["b"]` 或枚举取得 `Row`，任意 `string` 下标无法证明键属于该集合。
若 `type Key = "a" | "b"`，`Record<Key, Row>` 也支持 `table[key]`，前提是下标的所有候选都属于该键域。
已知下标的所有分支都必须匹配键域，不执行数字与字符串之间的隐式转换，也不展开任意映射类型。
在交叉类型中读取静态属性时，具名成员和匹配的有限键优先于开放索引。例如
`{entry: Row} & Record<string, Other>` 的 `entry` 取 `Row`，其他键仍可取 `Other`。
若索引来自 `Record<"entry", Other>`，两个类型都明确提供该键，值类型为 `Row & Other`。

当包导入没有可用的声明时，`Record<string, T>` 和只有一个开放字符串索引的内联对象可以约束成功读取的值。
下标可以是导入值、由导入类型直接标注的变量或它们的成员。接口通过 `Pick` 或 `Omit` 继承导入类型时，
先代入类型实参并检查成员过滤规则，本地声明优先。显式 `unknown`、未声明变量和被排除的成员都不能触发这条规则。
没有清单时，仅对缺少模块目标的包名导入保留该候选，继续报告未解析的导入。相对路径、项目别名和调用方已指定的映射不适用。
[跨文件测试](../../tests/semantics/typescript_signatures_test.go)覆盖 TS、TSX 和两档依赖分析。

### 外部接收者

在 TS / TSX 中，已绑定到仓外导入的类型标注和构造表达式提供接收者来源。
默认 checker 沿类型别名、未改写的局部常量、具名函数的显式返回类型和数组元素追溯到本轮绑定的导入位置。
这只能解释当前成员的来源，不创建外部声明，也不为下一跳提供返回类型。例如 `c.send().next()` 中，`next` 仍需独立证据。
当外部类型与仓内对象类型交叉时，checker 可单独查询显式写出的对象类型，保留其中的仓内字段。
`Client[]` 的 `push` 由数组模型判断，取出元素后才使用 `Client` 的来源。
联合类型的各个分支都指向仓外时才能这样归类。缺少项目清单的普通包名、
被遮蔽的导入、显式映射到空目标的导入，都不足以推导外部接收者。
见[外部接收者及重新绑定测试](../../tests/semantics/semantic_environment_test.go)。

### 声明环境

需要解释宿主 API 或包的返回类型时，可在构图前用[生成器](../../semantics/typescript/declarations.mjs)
把指定的 `.d.ts`、`.d.mts` 或 `.d.cts` 编译为 JSON。首次使用先在 CodeGraph 目录运行
`make setup-typescript-corpus`，以复用锁定的 TypeScript 编译器。示例中的路径由调用方提供。

```sh
node semantics/typescript/declarations.mjs ./types/runtime.d.ts tools=./vendor/tools/index.d.ts > declarations.json
```

未指定包名的入口用于全局声明和 `declare module`。
生成器也解析 `declare global` 中的 `export import` 别名，保留其目标的可见成员。模块内的局部导入不会因此成为全局名。带包名的入口还提取该模块的导出。
也可以把显式选择的模块名映射到同一个包清单。以下命令只请求根入口和 `tools/io` 两个入口。

```sh
node semantics/typescript/declarations.mjs tools=./vendor/tools/package.json tools/io=./vendor/tools/package.json > declarations.json
```

也可以让编译器从工作区源码选取入口。以下命令只为两个项目实际导入的 `tools` 公共入口生成声明，并额外加载全局声明。

```sh
node semantics/typescript/declarations.mjs \
  --project app/tsconfig.json --project tests/tsconfig.json \
  --package ./vendor/tools/package.json ./types/runtime.d.ts > declarations.json
```

已按快照准备好依赖时，可指定一个安装目录，由项目直接导入的包名选择清单。例如 `@demo/tools/io`
只查找 `./node_modules/@demo/tools/package.json`，再按清单解析公开入口 `./io`。

```sh
node semantics/typescript/declarations.mjs \
  --project app/tsconfig.json --node-modules ./node_modules > declarations.json
```

- `--project` 需搭配 `--package`、`--node-modules` 或两者。`--project` 和 `--package` 均可重复。
  `--node-modules` 只接受一个已有目录。选择清单时不遍历该目录，不向上搜索或回退到其他安装目录。
  缺少清单的包跳过。包目录的真实路径必须位于指定目录内，清单不能重定向到其他文件。
  重复指定同名包时，清单路径经绝对化和规范化后必须相同。混用符号链接路径和真实路径会被视为冲突。
  清单名称不匹配或选中的公开入口无效时会报错。
- 按 TypeScript 配置（含 `extends`、`files`、`include`、`exclude` 和 `allowJs`）
  选择 TS / JS 源文件，可包含配置目录外的文件。跳过声明文件，不递归追踪源码导入或 `references`。请显式列出各工作区项目。
- 提取静态 `import`、`export ... from`（含类型导入和再导出）及字面量 `import()` 类型和表达式，
  包括 JavaScript 的 JSDoc 导入类型和 `@import` 标签。
  按原始模块名的包名部分精确匹配清单，不展开 `paths` 别名、相对路径、拼接表达式或 `require`。
  若别名与包同名，请缩小项目或清单范围。选中的通配入口和显式 `resolution-mode: require` 会报错。
- 自动选取的模块按名称排序去重，可混用原有显式入口。
  未匹配的包不产生入口，所有输入合计没有入口时报错。生成器不会安装依赖或执行源码。

清单的 `name` 必须匹配包名。TypeScript 在 Bundler 模式下按 import 条件解析 `exports`，包括匹配具体子路径的模式。
没有 `exports` 的包使用目录或相对子路径解析。多个公开入口可共用声明文件。
未导出、没有声明或指向包外的入口会报错。编译声明时只读取可达的声明和包清单，忽略通配模块、可选方法及非公开成员。
调用方负责选择与快照一致的版本和声明依赖。脚本检查语法，未验证所有声明引用都能解析。
Go 构图只使用显式传入的材料，不依赖 Node.js，也不扫描工作目录。

**同时准备声明摘要和 checker 输入。** 加上 `--environment`，让两种分析复用相同的公开入口。
例如，在已准备好锁定依赖的项目中运行以下命令。生成器路径以 CodeGraph 仓库为基准。

```sh
node semantics/typescript/declarations.mjs --environment \
  --project app/tsconfig.json --project tests/tsconfig.json \
  --node-modules ./node_modules > environment.json
```

```go
// import "github.com/compforge/codegraph/semantics/typescript/tsgo"
var env tsgo.Environment
if err := json.Unmarshal(data, &env); err != nil {
    return err
}
opts.Components = []codegraph.Component{{
    Root: "app", TypeScriptDeclarations: &env.Declarations, TypeScriptLibrary: &env.Project,
}}
```

- 生成器只打包声明编译实际读取的安装目录内的声明文件和包清单。应用源码只用于选择入口。
  依赖内容会进入 JSON，请按依赖材料管理文件和缓存，避免将其提交到仓库。
- 该模式需要一个 `--node-modules` 目录。显式声明和声明依赖必须在此范围内。
  自动加载各项目 `compilerOptions.types` 共同指定且能在该目录的 `@types` 中解析的入口。
  生成器保留这些入口通过三斜线 `reference types` 指令传递引用的声明入口，避免两个编译器按各自版本选择不同的 `typesVersions`。
  项目有自定义 `typeRoots` 或未列出 `types` 时，不为整组项目推断公共类型包。
  如需不同的全局类型环境，请分别生成并使用。
- 源码、仓内清单和显式导入决定仍由构图方提供。[仓内入口](#编译器提供的接收者类型)随每轮构建重算。
  生成器不会复制完整的 `tsconfig`。同一组件的库和摘要共享组件根。

`TypeScriptLibrary` 为内置 checker 提供已选中的声明和包清单。`Files` 只接受相对路径的
`.d.ts`、`.d.mts`、`.d.cts` 和 `package.json`。`Roots` 必须指向其中的声明。
每个文件、根入口、路径映射及其目标与声明摘要共用 `MaxEvidence` 预算。
这些材料只用于证明符号来源与类型，图中只发布接纳的 Document 和仓内依赖。
第三方调用不会创建外部图端点，证据不足的调用保留诊断。
[联合分析测试](../../semantics/typescript/tsgo/project_test.go)同时核对外部成员、仓内属性读取、跨文件调用和同名变量遮蔽。
自定义 `TypeScriptProvider` 自行管理输入，不能与 `TypeScriptLibrary` 同时指定。

**第三方函数属性。** 对 `factory().send(data)`，checker 必须在第三方声明里找到必需属性
和唯一、与实参相符的调用签名。有限映射生成的属性（如外部类型别名里的 `Record<Keys, Handler>`）
通过映射对应的别名验证来源。开放索引、可选属性和联合接收者不使用这条规则。
适配器沿 `const` 别名、单个返回表达式的函数声明、条件表达式和 `??` 查找工厂结果。
所有分支均须来自依赖调用。仓内包装函数有属性赋值或删除时保留不确定性。
见[静态分析的边界](../static-analysis-limits.md#第三方接口与仓内实现)和[回归用例](../../semantics/typescript/tsgo/callable_property_test.go)。

**重载解析。** 需要完整参数类型或泛型约束时，通过 `TypeScriptLibrary` 给 checker 提供声明文件。
只传 `TypeScriptDeclarations` 时，默认适配器把支持的摘要签名按记录顺序写入本轮虚拟声明，由 checker 选择签名并实例化。
摘要只保留部分输入约束。推导结果说明调用成立时可能返回什么，无法证明实参满足原声明的全部要求。
见[声明文件测试](../../semantics/typescript/tsgo/provider_test.go)和[摘要测试](../../tests/semantics/declaration_environment_test.go)。

**只使用声明摘要。** 不传 `--environment` 时，输出格式保持不变。

```go
var env codegraph.TypeScriptDeclarations
if err := json.Unmarshal(data, &env); err != nil {
    return err
}
opts.Components = []codegraph.Component{{Root: "app", TypeScriptDeclarations: &env}}
```

`Root` 限定可引入这些声明的 TS / TSX 文档目录，`.` 覆盖没有更深组件的路径。
`NewBatch` 和 `SetInputs` 交给[适配器](../../internal/frontend/ecmascript/declarations.go)复制并检查摘要。全局名、模块、导出、类型、成员、单独保存的签名、每条选项约束及每个形参位置各占一项
`MaxEvidence` 预算，与已有模块和导入映射合计。更换摘要后可复用提取的 Facts 重新构图。
显式导入映射、仓内包和词法遮蔽优先。外部声明不会成为仓内图的节点或关系端点。

例如 `bridge.ts` 从 `"tools"` 转导出 `create as build`，使用方和转导出方均须在摘要范围内才能沿该路径识别外部绑定。
仓内模块仍保留导入依赖和别名位置。同一语句中其他导入项独立解析。
纯类型路径允许注解和 `typeof` 类型查询，不能据此推导运行时调用。来源冲突、名称缺失或无法枚举的外部星号导出
保留诊断。见[转导出测试](../../tests/semantics/declaration_environment_test.go)。

[适配器](../../internal/frontend/ecmascript/environment.go)按文档限制全局名和模块导出的可见范围。
`Root: "app"` 包含 `app/view.tsx`，不包含 `application/view.tsx`。JS 文档不使用 TS 声明摘要。
只传摘要时，[默认适配器](../../internal/frontend/ecmascript/tscall_summary.go)按需生成内存中的 `.d.ts`，让同一轮 checker 查询外部类型、属性、构造结果、函数和方法的参数及返回值。
没有形参记录时，已知返回值仍可使用，不能据此断定调用只接受零个实参。转换和查询计入 `TypeSteps`。

SDK 的路径映射对整个 Program 生效，无法按导入文件限定摘要。[编译器宿主](../../internal/frontend/ecmascript/tsprogram/program.go)在绑定前按文档和源码位置核对静态导入，只将获准的模块名指向私有声明。
全局名还须有外部来源、没有词法遮蔽且与源码拼写一致。宿主只为独立引用和对应声明设置私有标识，保留属性名、对象简写的键、原始源码和字节位置。
例如在 `Root: "app"` 下，`app/use.ts` 可使用 `tools` 的摘要，同名导入出现在 `other/use.ts` 或 `app/use.js` 时，不会取消前者的直接导入证据，也不会把摘要授予后两者。
动态导入、命名空间绑定和星号转导出不提供这条证明。具名的纯类型转导出还要求本轮参与查询的文档都能使用该模块摘要。
见[混合文档与接收者测试](../../tests/semantics/tscall_test.go)。
显式设置 `TypeScriptProvider` 时，由提供方管理 checker 输入。仅返回类位置时，适配器先查仓内成员，再查摘要中的外部基类。
下文说明摘要格式、生成器记录的事实和默认适配器可采用的证据。

摘要区分类型和值，保留构造结果、直接函数返回类型、必选成员、可选属性、字符串、数字、布尔值，
以及一层数组或 Promise。生成器从导出和全局类型向外展开两层成员，复用已有记录以表示递归。
数组或 Promise 包装不占用成员展开深度。到达深度上限时仍可保留已有类型和原始类型，
例如 `string[]`。若元素需要继续展开新对象，`?[]` 只说明它是数组。

生成器通过 checker 确认 `Map`、`ReadonlyMap`、`Set` 和 `ReadonlySet` 的全局符号只来自 ES 标准库后，
在摘要中保留具体实参。例如 `Map<string,t1>` 的值类型指向外部声明 `t1`。
`[...result.rows.values()].map(row => row.id)` 中的 `row` 沿用该声明，不会关联仓内同名类型。
这类应用可置于一层数组或 Promise 内，如 `Promise<Map<string,t1>>`，也可用 `Nullable` 标记整个值。
每个实参占一项证据预算，只能是字符串、数字、布尔类型或已收录的声明 ID。
任一实参未知、可空或还需一层容器时，集合整体记为 `?`。同名局部声明按自身成员处理，
与用户声明合并的标准库符号不再提供集合模型。旧摘要可继续读取，重新生成后才能提供集合实参。

为限制泛型实例的展开宽度，生成器按广度优先顺序统计每个声明已收录的不同类型实例。
同一声明达到 256 个实例后，成员引用的新实例记为 `?`。根入口始终保留，已分配的类型 ID 仍可复用。
发生宽度截断时，CLI 将受影响的引用次数写入标准错误，标准输出仍为声明 JSON。

联合类型及 checker 已展开的条件类型可以提供共同的非空类型。标量结果的非空分支必须指向同一类型，
或同属字符串、数字、布尔值中的一种。例如 `"open" | "closed"` 可按字符串推导。
分支含 `any`、未解析的类型参数或冲突的标量类型时，摘要保留 `?`，不会根据类型参数的上界选择分支。

当每个非空分支都是外部声明中的对象时，生成器向 checker 查询联合类型的公共成员和交叉类型的合并成员。
例如 `{ kind: "ok", key: string } | { kind: "failed", message: string }` 只能直接读取 `kind`。
`variants` 记录全部分支的类型 ID，`literals` 记录必选属性的单一字符串或布尔值。
在 `result.kind === "ok"` 成立的路径上，分析器将分支还原为 IR 联合类型，
沿用[条件收窄](#联合类型的条件收窄)规则读出 `result.key` 的字符串类型。路径汇合后仍按公共成员查询。
没有公共成员或对象来源不完整时保留未知。旧摘要缺少分支信息，需用新生成器重新生成才能启用收窄。

`Nullable<T>` 表示值可能为 `null` 或 `undefined`。例如必选属性 `key: string | null` 仍在
`properties` 中，类型为 `Nullable<string>`。判空之前，不能用它证明字符串索引。
`Nullable<string[]>` 的数组本身可空。元素可空的 `(string | null)[]` 只保留为 `?[]`，
同样的限制适用于 Promise 内部的值。使用新摘要前请先将读取方升级至 1.13.54 或更高版本。
旧摘要仍可读取，重新生成后才能获得新增的类型信息。

传入 `TypeScriptLibrary` 时，默认 checker 按源码位置区分全局名称的值、类型与命名空间。
只有声明全部来自传入的依赖文件，且没有仓内绑定时，才将该名称标为外部来源。
多个声明文件可以用 `var` 声明同一全局对象，并在同名的 `interface` 或 `namespace` 中补充类型。
各处 `var` 的注解必须解析到同一个对象类型。
对于 `declare global` 中的 `export import Runtime = API`，别名和目标都须来自传入的依赖。仅供类型使用的导入不能证明运行时的值。
`Runtime.Options` 和 `Runtime.version` 分别检查对应空间中的导出。直接调用、构造和命名空间函数调用还要核对外部签名、调用方式与实参。
类型冲突、局部遮蔽和缺失成员保留各自的绑定结果。单一外部可选属性可以证明读取来源，
但不能据此推断属性一定存在、可写或可调用。

可选属性单独记录在 `optionalProperties`，旧摘要缺少该字段时按空集合处理。
例如 `key?: string` 的读取有外部声明，值仍可能缺失。通过判空后，`table[tool.key]` 可以按字符串索引求值。
`?` 表示缺少可传播的类型，只能解释这次读取，无法据此推导下一级成员或调用目标。
函数和方法的 `parameters` 按位置记录上下文类型。固定参数个数相同，且所有重载在该位置的 checker 类型一致时，
生成器保留可表达的形参类型，用 `nullable` 标记可能缺失的值。冲突或未知的位置用 `?` 占位。
泛型签名和 rest 签名不提供这组形参。没有记录时，旧摘要仍可用于解析返回值。

例如 `install({run: event => event.label.trim()})` 中，若外部函数的参数是 `Task`，
`Task.run` 接收 `Event`，且 `Event.label` 是字符串，分析器就能沿参数、对象成员和回调签名确定
`trim` 的接收者。对象也可以从显式类型注解、嵌套属性或方法实参取得上下文。回调形参本身的显式注解优先。
可选函数属性仍在 `optionalProperties` 中。默认适配器可按唯一的外部属性声明确认读取来源，属性值仍可能缺失。
对 `hook?.(x)`，还须有形参记录，且 checker 选中该属性的调用签名，实参与之相符，才能确认外部调用来源。
空形参列表表示无参回调。普通可选属性没有调用契约。

外部类型可以通过属性或方法把仓内类型传回调用方。例如声明为
`interface Pair<A, B> { item: B; load(): Promise<A> }` 时，`Pair<Row, Note>` 的
`item` 指向第二个实参，`await pair.load()` 取第一个实参。解构 `const {item} = pair`
后，`item.save()` 可以指向仓内的 `Note.save`。外部类型本身不产生仓内端点。

生成器按 checker 的类型参数身份记录 `receiverResults`。其中 `typeParameter` 从 1 开始，
`nullable` 表示整个结果可能为空。成员原有的 `?`、`?[]` 或 `Promise<?>` 保留外形。
默认适配器在虚拟声明中保留接收者的类型参数，由 checker 在使用点[实例化](../compiler/analysis.md#泛型实例化)。
只有直接接收者与成员所属声明一致时才能采用该映射。类型别名可以保留声明身份，仓内子类不能借用基类的参数位置。
同名的方法类型参数有自己的作用域。重载结果不一致或缺少实参时保留缺口。
旧摘要仍可读取。重新生成后才能使用新增的映射。

外部工厂也可以从仓内对象取出方法签名。以这组声明为例。

```ts
interface Channel<F> { handle(fn: F): this }
declare function select<T, K extends keyof T>(owner: T, key: K): Channel<T[K]>
```

若 `source.send` 接收 `Row`，则 `select(source, "send").handle(x => x.save())` 中的 `x` 也接收 `Row`。
生成器在工厂上记录 `indexedResult`，在方法形参与返回类型的唯一类型实参一致时记录 `receiverArgument`。
默认适配器将这两项记录写成上面的索引访问和单参数接口。工厂结果类型含联合分支或另有 `receiverResults` 映射时，跳过这项转换。
[checker](../../internal/frontend/ecmascript/tsprogram/callback.go)按调用位置实例化 `T[K]`，保留接收者已有的泛型绑定。
目标须为必选成员，具有唯一来源和单一调用签名。模块命名空间按导出值查找，字符串键本身不产生调用边。

这条规则要求单一工厂签名、两个位置实参和不含转义的非空字符串键。也支持标准库
`Extract<T[K], (...args: any[]) => any>` 对可调用成员的筛选。更窄的条件、展开、显式类型实参、
动态键和缺少证明的成员不提供这条上下文。旧摘要缺少这两项信息时仍可读取，重新生成后才能启用推导。

[默认适配器](../../internal/frontend/ecmascript/tscall_summary.go)支持的 `overloads` 记录包括参数数目有上限的非泛型重载组，以及返回第一个类型参数的单一泛型签名。
若另有非空的 `parameters` 记录、含 rest 参数或任一候选无法表示，整组跳过。未记录类型的参数按 `unknown` 处理。
[调用点检查](../../internal/frontend/ecmascript/tsprogram/tscall_signatures.go)核对 checker 选中的声明、实参数量和可赋值性。
只要另一条签名也适用，就不采用该结果。交换声明顺序不能消除歧义。见[冲突与别名测试](../../tests/semantics/tscall_test.go)。

- 重载返回类型不一致时，按实参数量筛选。若省略可选尾参时已有同一声明块内更早的签名接受完全相同的参数类型，
  生成器会排除后一签名在该参数数量上的重复匹配。泛型、rest 和显式 this 不参与这项简化。可能调整优先级的特化签名保留原有参数范围。
- `options` 记录从零开始的实参位置、属性名、字符串或布尔字面量及属性是否必选。
  例如 `list({rich: true})` 可排除要求 `rich?: false` 的重载。选项实参须为直接写出的对象，每个字段须明确赋予字符串或布尔字面量。
  展开、计算键、重复键、`__proto__`、动态值、`null` 和 `undefined` 都会中断这项证明。
  调用含展开实参或候选不唯一时，后续成员和依赖该结果的下标读取也不能借用某个候选的返回值。
  生成器会在同一函数或方法中，让参数个数范围重叠、返回模型等价的重载共享结果引用。
  比较覆盖摘要记录的必选属性、方法、重载签名、容器和递归引用。类型参数仍按原签名处理。
  递归模型按成员引用逐轮细分，32 轮内未稳定则保留原结果。
  这种等价只用于外部成员查询，不改变声明身份，也不表示完整的 TypeScript 类型等价。
- 单一泛型签名不同时使用 `options`。例如 `get<Row>()` 的返回类型取自显式类型实参。
  只有摘要标明 `identity` 且唯一形参必需时，才能像 `identity<T>(x: T): T` 那样从实参推导结果。
- 仓内类可沿唯一的 `extends` 链继承外部实例成员。优先查找仓内声明。
  在 `child.add().save()` 中，若继承的 `add` 返回 `this`，继续在子类上查找 `save`。
  若签名明确返回基类，则按基类查找。`implements` 不提供继承成员。

见[声明环境测试](../../tests/semantics/declaration_environment_test.go)。

### 标准库类型模型

[语义环境](../compiler/README.md#语义环境)与项目查询共用 [TypeScript Go SDK 宿主](../../internal/frontend/ecmascript/tsprogram/program.go)和编译选项。
[适配器](../../internal/frontend/ecmascript/builtins.go)在空源文件上查询内嵌 ES2023 声明，进程内只缓存三类独立于项目的事实。

- 全局名称所在的类型空间和值空间。比如 `Record` 可用于类型位置，调用 `Record()` 仍需要值绑定。
- `Map`、`ReadonlyMap`、`Set`、`ReadonlySet` 各自的形参数量，用于[校验声明摘要](../../internal/frontend/ecmascript/declaration_types.go)。
- 仅提供接收者时，`string`、`number`、`boolean` 和 `?[]` 的必选具名成员以及成员是否为方法。`?[]` 表示元素类型未知的数组。

项目 checker 按各自快照解析链式调用和重载，直接给出选中的声明或成员来源。
例如 [DataView、TypedArray 和 TypeError 的测试](../../semantics/typescript/tsgo/provider_test.go)区分内建属性和方法。
缓存不持有项目源码、SDK 符号或 checker 实例。默认环境不加载 DOM、Node.js 或第三方类型包。

### 可选链中的回调参数

在 [`rows?.filter(row => row.active).map(row => row.label)`](../../tests/cases/testdata/typescript/properties/array-callbacks/)
中，只有 `rows` 存在时才会调用 `filter` 和 `map`。SDK 会给同一条可选链中的中间结果附加短路标记。
读取成员和查询调用签名时，frontend 用 `GetNonOptionalType` 去掉这个标记，
再按原有签名检查确定回调参数的类型。两个 `row` 都指向 `Row`，无需按数组方法名推断。

括号会结束可选链。`(rows?.map)(fn)` 的调用和 `visitor?.visit(fn)` 中声明为可选的
`visit` 都必须保留实际的 `undefined`，无法据此确定回调参数的类型。

### 函数与方法重载

[普通函数重载示例](../../tests/cases/testdata/typescript/calls/function-overloads/)中，两个签名和一个实现共享 SDK 符号。
Frontend 要求签名连续、修饰符一致，且同一作用域内最后一条声明提供唯一的函数体。
签名保留自己的参数作用域和源码位置。外层作用域与模块导出只提供实现对应的函数值。
因此同文件调用和跨文件导入调用都指向同一个实现。

[方法重载示例](../../tests/cases/testdata/typescript/calls/method-overloads/)中，`store.add("one")` 返回 `Single`，
`context.store.add(["two", "three"])` 返回 `Batch`。checker 用各次调用选中的签名确定下一次成员访问的类型。
两条 `calls` 边都指向 `Store.add` 的实现，签名仍可单独导航。

前端根据 SDK 符号核对同一类内连续的签名和紧随其后的唯一方法体，组成[声明组](../ir/README.md#声明与符号身份)。
静态方法与实例方法分别处理。接口签名、环境声明和有多个实现的方法不能由这条规则确定调用目标。

### 回调的上下文类型

> TS / TSX 的这些推导由 SDK checker 完成。以下保留历史设计和回归目标。

箭头函数、函数表达式和对象字面量中的方法可从变量注解、显式返回类型或仓内函数与方法的实参位置
取得[期望类型](../compiler/analysis.md#上下文类型)。例如 `visit("key", row => row.save())` 先取 `visit` 的第二个形参，
再取回调签名的第一个形参。显式 `this` 不占实参位置。函数类型别名保留定义环境，
`Store<Row>.visit` 的回调参数若直接引用类的类型参数，则在 `Store<Row>` 的应用处绑定 `Row`。
数组规则只用于已证明的数组。仓内类上同名的 `map` 仍按所选方法的签名推导。

[剩余参数](../compiler/analysis.md#形参位置与剩余参数)支持固定元组、同质数组和 `Parameters<F>` 转发的签名。
例如 `(...args: [string, Row]) => void` 的第二个位置提供 `Row`，`(key, ...xs) => xs[0].save()` 也能读取这个位置。
显式标注的剩余参数保留自身类型。传入展开实参后的位置、类型中的变长元组和需要从多份实参推导的泛型参数包仍保留未知。

`typeof` 查询局部值时，读取词法作用域中唯一绑定的声明类型。例如 `Map<string, typeof rows>`
可以沿 `rows` 的初始化表达式取得元素类型。某个读取点的临时收窄不会改写声明。
对于没有注解和初始值的 `let item`，变量注解、类型别名或形参注解中的 `typeof item`
可以使用到达查询点的赋值。回调形参还需满足[闭包捕获](../compiler/analysis.md#闭包捕获)的稳定性要求。
`typeof fn` 和 `typeof ns.fn` 可引用唯一绑定的仓内函数签名，其中 `ns` 是模块命名空间。
查询按值名称查找，支持 `import type` 和类型别名。类型专用导入只提供静态证据。
同名类型、未知值、重载实现和缺失的形参槽位均不能替代所需的函数签名。

对象字面量中的函数属性和简写方法（包括 `async` 方法）采用对象类型或接口上唯一可定位的成员签名，
包括能沿继承路径完成泛型替换的接口成员。交叉类型中只有一条分支提供该成员时，沿该分支的泛型环境解释签名。
期望类型可穿过嵌套对象、数组、元组、括号、条件分支和同步回调的返回表达式。
数组展开之后的位置保持未知。泛型调用缺少某个槽位的值实参约束时，可从期望结果反推该槽位，
包括 `Job<T>["run"]` 引用的方法签名中直接使用类型参数的位置。
例如 `Task<Row>` 的接口声明为 `run(item: T)` 时，`run: item => item.save()` 可保留对
`Row.save` 的依赖。写成 `async run(item) { item.save() }` 时也能推导出相同的参数类型。
在别名定义处写明的实参可以传递这份契约。例如 `type Job = Task<Row>` 中的 `Row` 始终在别名定义处绑定，
即使使用 `Job` 的文件另有同名声明。接口签名中的具体类型仍在接口声明处绑定。
显式形参注解优先。遇到展开实参时停止后续槽位匹配。重载歧义、方法自身未解出的泛型形参、
复合接收者的多分支签名均不据此推导。

### 成员选择与调用证据

继承、类字段、多候选、方法返回值、数组迭代和回调推导的证据最多为 `constrained`。
`typed_member` 表示这条推导路径。缺失类型、未支持的泛型替换与联合类型分支收窄不会触发同名属性搜索。

JS / TS / TSX 从 SDK 的属性访问节点取得具名成员及其直接接收者的源码范围。
TS / TSX 的 `await load<T>(x)` 中，调用范围从 `load` 开始，`await` 作用于调用结果。
调用绑定、实参提取与返回值推导共用这一边界。`(await load)<T>(x)` 则先等待被调用的值，保留括号范围。

JS / TS / TSX 的方法调用与属性读取共用接收者范围。项目 checker 可以直接返回[仓内声明位置](#编译器提供的接收者类型)，
包括泛型接口的属性、继承的方法和对象字面量的键。SDK 解码类型中的字符串转义，声明仍使用原文的字节区间。
类型检查给出静态目标，别名写入和回调替换后的实际调用目标仍可能不完整。
如果接收者类型已知，缺少目标方法时停止。`this`、局部实例初始化及显式导入的类也可提供方法候选。
只有简单接收者标识符缺少类型证据、成员名也没有绑定到声明时，才尝试同文件的同名类实例方法，置信度为 `speculative`。
[同名方法案例](../../tests/cases/testdata/typescript/calls/method-fallback/)中，`handler.run?.()` 能读取 `Handler.run` 的可选签名时，
不会猜测它调用了 `Local.run`。接收者为 `any` 且没有声明绑定时，仍保留这个推测。
接口签名和其他对象字面量中的同名方法不参与这种推测。链式访问不会仅凭末尾方法名确定目标。

函数值声明拥有自身函数体中的调用。作为实参直接传入的内联回调，其函数体中的静态调用依赖归属到
外围声明，例如 `items.map(x => format(x))` 保留对 `format` 的依赖。该关系不保证回调在运行时执行。
对象字面量中，标识符键直接接收箭头函数、函数表达式或生成器函数时，该 `Property` 形成 callable 边界。
例如 `function make() { return { run: () => work() } }` 中，`make.run` 持有指向 `work` 的 `calls`。
属性名不引入词法变量。TS 和 TSX 的[属性调用](../compiler/analysis.md#属性中的函数值)分别检查声明和函数体。
类字段的箭头函数和函数表达式各自形成 `Function`。例如 `#close = async () => { release() }` 中，
`#close.=>` 持有对 `release` 的调用。字段可写时，后续 `this.#close()` 可能调用另一个函数。
只有无显式构造器实现的 `readonly` 实例字段可以直接用初始化值证明调用目标。
静态字段、getter 和单独的接口属性签名也不提供这条证明。见[字段初始化用例](../../tests/cases/testdata/typescript/calls/field-initializers/case.toml)。
若同步函数只把一个形参写入另一个形参的静态属性，且该次调用是读取前唯一可达的写入，可沿[同一次调用的实参](../compiler/analysis.md#属性中的函数值)恢复目标。

其余函数表达式独立形成 `Function`。例如 `function make() { return () => work() }` 中，
`work()` 的调用者是 `make.=>`。构造闭包时不会自动产生从 `make` 到 `work` 的调用边。
匿名函数以 `=>` 或 `function` 关键字定位，同一作用域中同名的函数由各自的源码位置区分。
具名函数表达式以内部名字定位，该名字只在函数体内可见。计算键与字符串键下的函数也能独立承载依赖，
但无法仅凭键确定外部调用的目标。

### 构造器

JS、TS 和 TSX 共用构造器提取逻辑。SDK 的 `ConstructorDeclaration` 有实现体时，
以 `constructor` 关键字定位 `Constructor`，签名保留访问修饰符和参数。
类通过 `contains` 和 `encloses` 关联构造器，构造器持有函数体中的调用。
直接编译和检查点恢复都从 `contains` 读取类的直接构造器。只有唯一的构造器实现才能将 `new` 的调用目标从类细化到构造器。

[匿名类表达式](../../tests/cases/testdata/typescript/calls/class-expressions/)以 `class` 关键字定位类声明。
在 `const Box = class extends Base { ... }` 中，`Box` 绑定变量，`Box.class` 持有继承关系和成员。
显式构造器的限定名是 `Box.class.constructor`。同一作用域中的多个匿名类按源码位置区分。
具名表达式 `const Box = class Inner { ... }` 的 `Inner` 只在类内部可见。

`constructor(readonly value: string)` 同时引入局部参数和类字段。裸名 `value` 在参数作用域绑定，
`this.value` 指向 `Box.value`。无实现体的重载签名和环境声明不单独发布构造器节点。

`new Box()` 的 `uses_type` 指向类。调用解析从已绑定的类查找它直接声明的构造器，
有唯一实现时，`calls` 以 `constructor_implementation` 为依据指向 `Box.constructor`。
否则保留 `constructor_syntax` 指向类，不沿继承链猜测实现，也不为隐式构造器建节点。
重载调用能定位到唯一的实现体。后续成员访问仍需独立的接收者类型证据。
见[跨文件构造器用例](../../tests/cases/testdata/typescript/calls/constructors/case.toml)。

## 方法契约

TS / TSX 分别记录显式类型关系和方法契约。具名基类与显式接口的 `extends` / `implements`
在唯一语法绑定时为 `exact`，有多个候选时为 `constrained`。方法不匹配时仍保留这些类型关系。

对类直接声明的方法，[层次查找](../../internal/frontend/ecmascript/method_contracts.go)
沿 `extends` 选择最近的同名基类方法，沿显式 `implements` 查找接口或其父接口的同名方法。
[项目 checker](../../internal/frontend/ecmascript/tsprogram/contracts.go) 对每条子句上的实际类型查询成员，
按 TypeScript 可赋值规则比较实现和实例化后的签名，包括方法类型参数和推断返回值。
例如 `Mid<T> extends Base<T[]>`，`Impl implements Mid<number>` 时，
`Impl.take` 要满足 `Base<number[]>.take`，目标仍指向声明 `Base.take`。

两次查找必须指向同一份仓内声明。构造器、访问器、私有方法、重载歧义、静态与实例方法错配、
可见性收窄均不能证明契约。签名中出现 `any` 时保留缺口，避免接受缺失材料导致的 SDK 恢复结果。
检查覆盖替换后的类型实参、仓内对象成员和回调签名，递归形状按符号展开一次，库声明内部不展开。
例如 `Sink<Missing>` 中依赖类型参数的方法可以在[补料后解析](../../tests/semantics/type_relations_test.go)，
同一个接口的 `ok(): number` 可独立确认。

通过校验的基类方法产生 `overrides`（`base_method`），接口方法产生 `implements`（`interface_method`）。
关系位置是实现方法名，证据位置是目标方法名，置信度受父类型绑定路径限制，最高为 `constrained`。
独立编译器参照与未评估范围见 [TypeScript 仓库评测](../verifier/typescript.md)。

## 调用参数与资源引用

JS / TS / TSX 遍历 SDK 调用节点，提取函数调用与构造表达式的浅层参数、
源码范围、ESM 绑定或未遮蔽全局身份，保存在 `Facts.Invocations`。具名别名、namespace/default
导入及局部遮蔽参与绑定；未知目标保留语法事实，不能仅凭名称套用库语义。
参数保留原文、无转义字符串值、spread 标记和当前模块 URL 语法，不递归执行或求值。

语言适配器不识别文件读取 API，也不自动把字符串视为文件路径。
启用 `Options.ResourceReferences` 后，所属声明或文件通过 `uses_resource` 连接目标 Document。
发布 `ResourceUse` 时可沿 `binds_to` 查看同一目标。规则与补料行为见[资源引用](../resources.md)。
