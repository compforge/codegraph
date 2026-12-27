# 语言能力与限制

本篇说明语言适配器能从已提供源码中建立哪些证据，以及哪些行为仍缺少静态依据。
组织身份见 [命名空间组织](namespaces.md)，接入新语言见[适配器契约](#语言接入)和[语言 Pass 登记](pass.md#语言如何选择-pass)。

## 语言专题

各篇从一个源码案例出发，说明 SDK 提供的事实、向 [Compiler IR](ir.md) 的转换、[Compiler Pipeline](pass.md) 中的使用位置和 CodeGraph 补充的分析。
新增 case 时按[缺口定位步骤](compiler.md#如何扩展语义分析能力)核对各层证据。

| 入口 | SDK | 案例 |
|---|---|---|
| [Go](go.md) | `go/parser`、`go/ast`、`go/types` | 直接调用、方法值和方法表达式 |
| [Python](python.md) | Gopy parser、lexer、symtable | 名称遮蔽、模式捕获和多继承 |
| [JavaScript](javascript.md) | TypeScript Go SDK 的 JS 解析及项目检查 | 转导出、函数值读取和调用 |
| [TypeScript](typescript.md) | TypeScript Go SDK 的 binder 和 checker | 重载签名、唯一实现与返回类型 |
| [TSX](tsx.md) | 同一 SDK 的 TSX 解析及项目检查 | 组件读取和属性表达式中的调用 |

## 查询能力

自 1.14.4 起，源码前端只支持 Go、Python 和 TypeScript 系列（含 TSX、JavaScript）。
`Language(path)` 返回匹配的适配器名，未知路径返回空字符串。`Languages()` 同时列出清单读取器。
`Capabilities()` 描述可产生的事实类别。未注册的语言没有能力条目。
材料处理见 [Document 契约](document.md)。

### SDK 迁移范围

TypeScript Go SDK v7.1.2 要求 Go 1.27 或以上版本。源码和配置解析使用区分大小写的虚拟文件系统。
`class extends` 的基类是值表达式，`implements` 和 `interface extends` 引用类型。
适配器通过 SDK 的 `GetHeritageClauseElementName` 读取两种节点，保留限定名和类型实参的源码范围。

单文件声明、导入、显式导出、具名引用和调用优先使用 SDK 语法节点。
JS、TS 和 TSX 的成员推导由 [TypeScript checker](compiler.md#编译器提供的接收者类型) 负责。
Partial Compilation 只使用本轮接纳的文件和显式提供的依赖。无法在当前快照定位声明时，保留未解析的使用位置。
Go 用 `go/types` 校验调用和实例化，Python 用 Gopy 识别闭包存储与模式绑定。
JS、TS 和 TSX 的静态键、解构、回调和成员写入结合 SDK 节点与到达定义判断。
动态键、未知回调实参、缺少声明环境的重载和无法验证的跨调用写入仍可能缺边。
缺失关系不能作为无依赖的证明。以下细分规则说明共享分析能消费的证据及回归目标，
当前前端能提供的证据以[前端说明](frontend.md)和实际构建结果为准。

## 文件结构

Graph 通过 encloses 和声明位置保留词法嵌套，通过 contains 保留语义成员归属。
消费侧从节点和关系生成文件 outline，见 [从 Graph 读取文件结构](query.md#从-graph-读取文件结构)。

各适配器从 SDK 节点获取声明和名称位置，按词法嵌套建立所有权。

## 声明文档

`Capability.Documentation` 表示适配器支持普通声明文档提取；`Limitations` 同时声明语言规则。
文档复用已有解析过程，绑定到具体声明发生位置，不按裸名称关联，也不从普通文档推导 marker。

| 语言 | 提取范围与归属规则 |
|---|---|
| Go | AST 关联的声明、字段和接口方法前置文档注释；单项声明可继承组注释，多项组注释不分配给某个成员；不提取行尾注释 |
| Python | 类和函数体的首条普通字符串表达式，包括嵌套、decorator、async、括号和相邻字符串；排除 bytes、f-string、后续字符串与模块 docstring |
| JS / TS / TSX | 已提取声明紧邻的独立 JSDoc 块，支持 export、ambient 和单项变量声明包装；排除空行分隔、行尾及多项变量语句的共享注释 |
| 其他语言 | 尚未提供普通文档提取，Documentation 为 false |

源码原文及坐标契约见 [查询示例](query.md#读取声明文档)。空列表表示当前提取规则没有得到文档，
不能据此判断源码在所有文档约定下都没有说明。

## 共同证据规则

对同一个 `start()`，使用方可以问两个问题。哪条声明依赖 `start`，看 `calls` 的两端。
源码在何处使用这个名字、是否经过本地别名，看 `CallSite`、`binds_to` 和 `aliases`。
[源码导航](relations.md#源码使用与目标绑定)与直接依赖共享证据。作用域遮蔽会阻止错误的同名回退。

`Capability.References` 列出适配器支持的使用角色，`SourceItems` 描述模块项，`Relations` 描述关系。
Go、Python、JS / TS / TSX 共同登记 `calls`、`reads`、`writes`、`uses_type`、`captures`、`extends`。
实际能绑定的语法范围见各语言章节。`overrides` 等推导出的契约关系可以没有独立的使用位置。

| 语言 | 其他使用角色 | 模块项与修饰覆盖 |
|---|---|---|
| [Go](../internal/language/adapters/golang/capability.go) | 无 | Import 保存显式别名及未解析路径，隐式本地名依赖已加载包名 |
| [Python](../internal/language/adapters/python/capability.go) | `decorates` | Import 保留每项名称和别名，修饰应用连接已保留声明，隐式公开名称不生成 Export |
| [JS / TS / TSX](../internal/language/adapters/ecmascript/capability.go) | `decorates`，TS / TSX 另有 `implements` | Import / Export 保留具名、default、namespace、通配、侧效应项及 typeOnly，支持嵌套具名 namespace 的显式导出 |

使用位置按[分析级别](pass.md#分析目标与执行计划)和[发布范围](admission.md#发布实体选择)保留。
`referenceKind` 表示使用角色，`occurs_in` 指向所属声明或 Document。
目标未知时可保留位置。识别为[外部依赖](build.md#仓内目标与外部依赖)时，无需创建外部符号。

动态基类表达式保留角色与原文，不求值；未解析基类/接口的角色不依赖目标是否入图。
非字面量动态导入保存 dynamic 项和原文；默认导出表达式没有已保留声明时保存 Export 和诊断。
只含静态导入和带模块路径的转导出的文件直接由 SDK 解析，支持 `export type *`。
含声明与模块语句的文件也由同一个 SDK 解析。

imports 连接语言组织单元，具名导入及显式转导出还可连接最终声明。
模块绑定供引用、调用及显式类型关系共用；候选模块或目标的不确定性沿转导出链保留。
路径长度不会自动降低关系 confidence，业务传播策略由消费者定义。

`Facts.Calls` 中的 `Location` 覆盖完整调用表达式，`NameLocation` 只定位被调用的名称。
Go、TypeScript 与 TSX 的 `TypeArguments` 按书写顺序保留显式类型实参的源码范围。
这些范围供后续分析使用，不代表已经完成类型代入。
`Facts.Calls.Targets` 保存语法提出的名称、接收者类型、模块限定及依据，不表示运行时分派结果。
候选方法可以沿已绑定的 extends 查找；直接同名方法停止该分支，多个基类保留候选，重复祖先去重。
继承调用使用 constrained / inherited_method，并受导入与 extends 必要环节的精度上限约束；implements 不作为继承依据。
已知接收者或类型的调用采用 constrained；缺少接收者约束、仅按方法名提出的目标采用 speculative，
即使只有一个同名方法也不升级。具体分级由已有语义证据决定，不由 Basis 名称直接决定。
动态实现选择、运行时方法修改、未知回调及未建模闭包保留缺口。

候选解析消费已加载材料，遵守取消与预算；补料后重解析，失败批次不发布部分关系。

## Go

同目录同 package 名的源码贡献 Package；提供 go.mod 或 ModulePath / Component.GoModule 时，Module
通过 contains 组织所辖 Package。最具体模块根决定归属，目录嵌套不推导父子包或父子模块。

### 声明与组织

提取函数、方法、命名 struct/interface、字段、接口显式方法、其他命名类型、类型别名、
变量和常量（含同组多名称声明），以及声明文档注释 marker。
var/const 的空白标识符不声明节点；其类型和初始化表达式仍贡献引用及调用。Type 表达其他命名类型，TypeAlias 表达显式别名，
不会因右侧语法而丢失别名身份。

命名 struct/interface 和有归属的匿名嵌套成员保留上游提供的层级；提升成员不展开。
同组字段各有身份并互为兄弟，内嵌结构体字段按非限定类型名命名。
Go 函数字面量以 `func` 关键字定位，作为独立的 Function 拥有闭包体内的调用。
[函数值绑定](analysis.md#函数值绑定)支持直接调用、`go`、`defer` 和局部变量间的复制。
例如 `f := func(){ work() }` 后的 `g := f` 和 `g()` 将调用指向同一个字面量。
沿复制链逐个检查词法绑定。只要出现非初始化写入、取址或包级存储，就不再从该链推导字面量目标。
选择方法时可能隐式取址，例如 `f.Swap(cb)` 或 `swap := f.Swap`。提取时尚未解析方法集，因此对这类接收者保守地按取址处理。
这种检查覆盖整个函数，包括嵌套闭包中对捕获变量的写入。它不区分重赋值前后的调用。

调用回调形参时，Go 按 AST 中函数声明和函数字面量的参数顺序登记[跨函数值流](analysis.md#跨函数值流)。
例如 `func Run(f func()){ defer func(){ f() }() }` 和 `Run(load)` 让闭包里的 `f()` 获得指向 `load` 的推测调用边。
支持具名包函数、字面量、稳定局部复制和形参转发。形参签名本身只提供类型信息。
对 `Apply[F ~func()](cb F)` 中的 `cb()`，`go/types` 对完整调用的检查结果可以证明形参可调用，包括无返回值的调用。
同一规则适用于类型参数表示的直接函数字段。调用目标仍需稳定实参或初始化值。约束不能保证可调用时保留缺口。
被调函数或方法须有固定参数表，实参与形参数量须一致。方法表达式显式传入接收者，位置无法对齐时保留调用缺口。
对于定长调用，按调用点的签名区分合法、非法和证据不足。这也覆盖[绑定方法、稳定别名和函数字面量](../tests/semantics/go_operand_validity_test.go)。
仅对诊断位置落在调用内的表达式用同包的 `go/types.CheckExpr` 单独复查，排除结果使用方式造成的报错。
实参数量或类型不匹配、常量溢出、类型实参过多及泛型推断冲突等明确非法的调用不提供回调或接口注入证据，仍保留直接调用引用。
例如 `Run(load); Run()` 中，后一次调用缺少必需参数，仍可从前一次得到 `load`。
输入不完整时保留可独立判断的实参，无类型常量等待调用上下文确定类型。例如 `Use[T ~int8,V any](f func(), a,b T, v V)` 的调用 `Use(load,1,int8(2),missing)` 仍可提供 `load`。
若 `Use[T any](f func(), s Sink, x Missing[T])` 缺少 `Missing` 的声明，无法推断 `T` 时仍保留已知回调和接口实现的推测边。
若缺失的类型出现在约束 `T ~[]Missing` 中，形参 `T` 和 `[]T` 仍有声明。例如同为 `T` 的两个实参都是 `[]int{}` 时，保留推测边，补入 `Missing` 后再检查约束。
若一个是 `[]int{}`，另一个是 `[]string{}`，`go/types` 可在实参处独立确认推断冲突，排除该次调用。嵌套调用内部缺少输入时，其已知返回类型仍可参与这一判断。
若推断中断，SDK 可能尚未检查常量是否溢出，此时保留推测边，补入声明后再按完整调用判定。
回调实参本身未知或多返回值无法逐个对齐时，仍会阻止回调目标合并。
暂不从可变参数和工厂返回值推断回调。

具名结构体的直接函数字段可以从带键字面量取得实现。字段类型支持直接书写的函数类型和直接声明为函数类型的具名类型。
例如 `type Job struct{ Run func() }`，`job := Job{Run: load}` 后的 `job.Run()` 读取 `Job.Run` 并调用 `load`。
局部稳定复制保留该初始化来源。可以直接传入 `Use(job.Run)`，也可以先复制字段再传参。
把结构体按值传给函数后，只有已观察到的输入都可解释时才发布推测目标。
省略字段的完整字面量提供零值。非键值字面量、未知输入、重赋值、取址和可能隐式取址的方法选择都会中断推导。
暂不追踪指针接收的结构体、提升字段或嵌套字段。
包及跨文件接收者归属规则见 [命名空间组织](namespaces.md)。

### 语言原生入口

`Capability.Entrypoints` 声明语言适配器是否识别入口，`Node.Entrypoint` 发布识别结果，
Cypher 可按 `n.entrypoint = true` 查询。Go 将没有接收者、类型参数、参数及返回值的 `init`
函数，以及 package main 中满足同样签名的 `main` 函数标记为入口。普通包的 main、同名方法
和无效入口签名不标记。入口节点仍保留正常声明与使用关系，消费者决定是否从分析报告排除。
框架回调、测试 Harness 入口及其他语言的入口尚未识别；false 只表示未识别到入口。

### 引用与类型线索

外部 Go 包缺少别名时，可用版本后缀和 go- 前缀约定识别可能的包名。
仓内声明的实际包名和显式别名优先，这些命名约定不会创建绑定关系。
名称优先由 `go/types` 的对象身份绑定，包括别名导入、点导入、包内跨文件声明和被遮蔽的预声明名称。
单文件提取保留可能被遮蔽的位置，组装快照时按包声明和导入筛选待查名称。SDK 确定的包限定符记录导入来源。
同文件可证明的词法引用为 exact，同包跨文件和 import 名称匹配的引用为 constrained。
同组多名称 var/const 的引用按各自声明绑定，局部同名声明遵循词法遮蔽。

`O1` 和 `O2` 将 `go/types` 确认的预声明函数调用计入 `builtin / resolved`，保留实参中的独立依赖。
例如 `len(s)` 在补入同包的 `func len` 后改为指向该声明，先前发布的图仍保留原有解析结果。

当 `T(x)` 或 `pkg.T(x)` 中的 `T` 唯一绑定到类型声明或类型别名时，按类型转换处理。
保留 `uses_type` 和对应的 `TypeUse`，不发布 `CallSite`，也不产生调用诊断。
按完整 callee 表达式是否表示类型判定，SDK 缺失时再查唯一的类型绑定。参数中的调用、遮蔽类型名的局部函数值仍独立解析。
补入其他文件后，按本轮绑定重新判断。

`F[T](x)` 和 `pkg.F[A, B](x)` 沿用同一分类规则。适配器从 Go AST 的 `CallExpr` 提取应用和类型实参，按完整范围区分嵌套调用。
单个方括号也可能表示索引。局部绑定能证明 `handlers[i]` 是元素访问时，不把 `handlers` 当作被调用的函数。
跨文件名称在单文件提取时可能仍有歧义，构建时按 SDK 实例化信息和表达式类型区分。

复合字面量的字段键按 SDK 绑定的直接字段提出 constrained / composite_field；map、数组键保留词法引用。
当外层数组、切片或 map 明确给出元素或键的类型时，嵌套字面量可以省略类型，例如 `[]Item{{Key: 1}}`。
无法从容器恢复具名类型时，字段键保留缺口。

成员引用与调用优先使用 [go/types 的选择结果](compiler.md#go-成员选择)。
例如 `Identity(row).Name` 可以通过推断的类型实参绑定到声明 `Row.Name`。
嵌入接口合并同一方法时，保留各分支的声明来源。结构体经多条同深度路径提升同名成员仍有歧义。
Partial Compilation 只检查本轮接纳的包。未得到可用的选择结果时，适配器使用以下接收者线索。

- 显式类型、局部初始化和变量别名提供字段、方法与接口嵌入方法的候选。
- 对同包另一文件中的 `defaults.Label`，按包作用域查找变量 `defaults`，在声明文件中解释显式类型、
  复合字面量或取址字面量。局部同名变量仍按其词法绑定解析，普通源码不使用测试文件中的声明。
- 对标准库 `slices.Clone`，结果保留切片类型，索引后的元素仍能提供字段读写与方法选择的依据。
  显式类型实参优先。按导入路径和别名识别，局部遮蔽和其他包的同名函数不适用。
- 成员链沿字段声明类型传播。匿名结构体的直接字段可以提供下一次选择所需的类型，字段类型使用定义文件的导入环境。
  若外层字段拥有嵌套声明，按该字段的命名空间绑定读写。同组字段即使共享类型语法，也各自保留声明身份。
- 对 `Pair[A, B any] struct{ Item B }`，选择 `p.Item` 始终指向原字段。若 `p` 的类型是 `Pair[Row, Note]`，
  继续解析 `p.Item.Save()` 时按第二个槽位取得 `Note`，并在实参所在文件解释其导入名。
  [显式实参](../tests/semantics/go_member_propagation_test.go)可经过类型别名、底层类型、嵌入和容器继续传递。
  缺少所需实参时保留字段目标。泛型函数的实参推断由 checker 完成。
- 接收者经过字段或元素投影后，在提供类型的文件中检查包名。只有推导结果一致指向仓外时，
  才将下一次成员访问标为 external。保留源码位置和仓内字段依赖。缺少类型、存在混合来源或可能属于仓内模块时保留缺口。
- 索引、range 和 channel 接收操作从容器元素或键获得线索，函数体内的 `...T` 参数按 `[]T` 处理。类型断言保留断言类型。
- 在 `load := Make` 后调用 `load().Save()`，可沿包内其他文件或导入包的函数签名确定结果类型。
  多次赋值产生的函数候选保留为 constrained，不按源码顺序认定最后一次赋值生效。
- 函数、方法及有签名回调沿已加载返回类型传播，多返回值按槽位对应，空白变量不改变槽位。
  稳定局部复制同时保留显式函数类型和原函数或成员位置。任一声明缺失时仍可使用另一路签名。
  普通函数和函数类型变量使用 Go SDK 在调用点给出的签名，泛型函数、方法和函数字段使用实例化后的签名。
  可投影仓内具名类型、其指针，以及由数组、切片、map 和 channel 组成的嵌套容器。
  展开别名后仍按声明和实参槽位解析泛型结果，匿名结构体可提供直接字段的类型。
  [不完整的泛型结果](compiler.md#不完整的泛型结果)可沿 SDK 确认的函数、方法或函数字段（含提升字段）恢复局部类型。
  嵌套具名类型和别名保留各自的实参，map 的键和值可以独立恢复。对只发送的 channel 执行接收操作时，后续成员调用保留诊断，不生成同名推测边。
- 类型线索保留声明文件的导入与词法上下文，跨文件使用时不套用调用方环境。
- 类型别名共享目标；新定义的具体类型仅共享底层字段，不继承底层接收者方法。

对 `switch v := x.(type)`，只有单个非 nil 类型的 case 为该分支的 v 提供类型线索。
同名局部变量遵循词法遮蔽，多类型 case、nil 和 default 不借用其他分支的类型。

字段、方法值、方法表达式和方法调用共用选择器查找。按结构体嵌入深度逐层查找，直接成员优先。
最浅匹配层只有一条路径时，读写或调用以 constrained 指向可访问的原声明，
后续成员沿字段类型或方法返回值继续传播。同层多条路径即使指向同一声明也保留歧义。
复合字面量的键只匹配直接字段。

选定成员后再判断指针接收者是否可用。嵌入 `T` 时，可寻址变量或指针可以调用提升的指针方法；
嵌入 `*T` 时，外层值也能调用。返回的非指针临时值和 map 的非指针元素不能隐式取址，
切片元素可以。`T.M` 与 `(*T).M` 按各自的方法集解析。接收者已知时，歧义或不可用的方法
保留缺口，不按方法名猜测其他目标。

类型语法与值表达式分开处理，泛型实例化不当作容器索引；递归类型与循环赋值的传播有界。
未知签名、泛型实参替换与未知接收者可能保留 unresolved_reference。
局部类型保持词法身份，同名预声明标识符不使真实成员使用被过滤。

### 调用与类型关系

解析静态同包函数及模块内导入函数调用；显式接收者、局部初始化和函数/方法别名可提出调用候选。
重赋值保留可能目标，不作语句流判定。接收者未知时仅在同包按方法名提出候选，不匹配普通函数。

对已解析的定长包函数调用，[Go 适配器](../internal/language/adapters/golang/interface_arguments.go)按实例化后的签名检查传给具名接口的 `T{}` 和 `&T{}`。
只有实际表达式可赋给形参且方法映射完整时，[共享分派](analysis.md#接口实参分派)才在原接口调用之外增加 speculative / interface_argument，
证据指向注入位置。值实参不会自动取址。嵌入接口与提升方法保留原声明，接口身份和类型实参共同限定候选。
接收者类型已具体化时，不同对象可共享同一接口候选。
在 [泛型函数体](../tests/semantics/go_generic_calls_test.go)中，`Inject[T](s Sink[T], t T)` 的 `s.Send(t)`
只使用该函数对应形参的注入。显式和推断的类型实参都适用。稳定复制保留形参来源，重赋值或取址会中断推导。
同包测试可见本包及其他包的生产注入。按源码声明位置将测试接收者及其嵌套类型实参映射到生产视图，由 `go/types` 判断实例是否相同。
测试文件注入不扩散到生产文件调用。变量实参、变参和方法调用不提供这类证据。

interface 嵌入形成 extends，目标保留源码写明的接口或别名。struct 嵌入表达组合。
同包具名具体类型与非空普通接口按 `types.Implements` 依次检查值和指针，支持提升方法、嵌入接口、
导入类型、别名和复合签名。空接口、含类型项的约束和未实例化的泛型声明不参与配对。
匹配成功时，同时发布 constrained 的类型和方法 implements。类型边的 value_method_set 表示值方法集已满足契约，
pointer_method_set 表示只有指针满足。方法边使用 method_signature，重复到达同一对声明只发布一次。

缺少方法、形参数量不符或已知类型冲突会排除整组实现关系。只缺签名中的部分类型时，保留
speculative / method_name_set 类型候选。若 SDK 仍保留泛型实例或匿名结构体，可用其他已知实参和字段排除不匹配的候选。
此时没有方法边，也不能据此增加调用目标。

不评估 build tags，不从宿主机加载依赖。`//go:embed` 记录 `unsupported_resource`，不读取嵌入资源。
能力测量与独立参照见 [Go 仓库评测](corpus.md)。

## Python

### 模块与导入

Gopy AST 提供函数、类、赋值目标、源码导入和调用。元组和列表解包按名称分别记录声明位置，类体中的赋值目标投影为 Field。
Gopy 符号表区分局部存储、显式全局存储和闭包变量。普通函数局部名称保留词法绑定。
内层函数通过 `Free` 引用外层的 `Cell` 时，两处指向同一份可捕获的存储。
import 指向 Module / Package，from-import 与 alias 可连接已加载声明。
函数内的同名 import 遮蔽外层导入，其他函数仍使用各自可见的[导入项](analysis.md#从导入项到使用位置)。显式导入的类可以参与构造与方法绑定。
参数的简单类型注解和单层限定名（例如 `sdk.Client`）在函数定义处绑定。函数体中的同名参数或局部赋值不会改变注解的来源。
对于 `client = sdk.Client()`，适配器记录调用和写入位置，只有本轮快照能唯一绑定到类时，才把调用结果作为实例。
对于 `stream = open_stream()`，若调用唯一指向无装饰器的模块级同步函数，且该函数不是生成器，
其简单返回注解可用于后续 `stream.close()`。在函数定义处解析注解，允许导入别名和单层模块限定名。
赋值仍服从到达定义，返回类型证据最多为 `constrained`。
[Partial Compilation 回归](../tests/semantics/python_annotation_bindings_test.go)覆盖缺少模块、同名类、补入模块及改写前的副本。

同名导入与简单赋值按[到达定义](analysis.md#到达定义)解析。分支内读取本路径的写入，汇合处合并仍可达的候选，
模块转导出读取正常出口的绑定。直接复制函数值时，目标取决于赋值当时的来源。删除或未赋值的路径会阻止确定的导入绑定。
`for` 和 `while` 的回边参与[数据流求解](analysis.md#数据流求解)，`break` 跳过循环的 `else`，`continue` 回到下一次迭代。
`try` 的[异常控制流](analysis.md#异常控制流)保留各个 `except`、`else` 和 `finally` 的执行顺序。
带类型的 `except` 保留匹配和未匹配两条路径，裸 `except` 接收剩余异常。`except E as e` 在离开处理分支时删除 `e`。
当 `E` 唯一绑定到仓内类时，处理分支中的 `e` 可按该类解析成员。重新赋值使证据失效。元组和未解析的筛选条件不提供单一实例类型。
`except*` 按顺序处理异常子组。后续分支能看到前面分支的写入，`as` 绑定的是子组，不能按单个异常实例解析。
`with` 按顺序求值上下文管理器并绑定 `as` 目标，随后进入语句体。
`match` 按源码顺序测试各个 `case`。模式匹配成功时先绑定捕获，再求值 guard。
离开这些区域时保守处理可能改写的名称。分析器不推断模式穷尽性、动态匹配协议或上下文管理器抑制异常的结果。
见[控制流与捕获回归](../tests/semantics/python_sdk_flow_test.go)。

Gopy 在文件模式下直接生成映射项、类关键字项和 `|` 分支。[Python 适配器](python.md)使用同一份字节输入提取 AST 和 token，
在构建符号表前保留原始子模式，按源码位置绑定捕获名。
延迟执行的函数体不根据定义位置推断外层写入的先后顺序。
模块作用域里的普通绑定也能用于注解，例如 `T = TypeVar('T')` 经包转导出后，`value: T` 仍指向原声明。
`from . import name` / `from .. import name` 保留相对包锚点，可沿已提供的包 initializer 转导出绑定。

绝对 import 缺少运行时搜索路径证据，即使只有一个本地目标也保持 constrained。
路径候选来自快照根、与导入首段同名的当前文件祖先目录，以及最近的 pyproject.toml 所在目录
和它的 src 子目录。这样同项目的 tests 目录可以引用旁边的包。
无关目录不会自动成为搜索根。普通包、类型桩及 namespace package 边界见 [命名空间组织](namespaces.md)。

独立脚本的目录可能出现在 Python 搜索路径中。当上述根都未命中，且导入文件所在目录没有
`__init__.py` 或 `__init__.pyi` 时，`from jobs import work` 和 `import jobs as api`
可以指向同目录唯一的 `jobs.py` 或 `jobs.pyi`。此规则只适用于单段绝对模块名，
保留 `constrained` 置信度。同名包、源码与类型桩并存、gitlink 边界或调用方显式指定的
空目标都会阻止这项推断。分批构图补入包初始化文件后，重新判断已有导入和调用。

不执行包初始化或动态搜索路径；星号导入、未起 alias 的多段模块属性及动态属性查找保留未解析事实。

### 词法绑定与调用

对未改写的 `x: T | None` 或 `x: None | T` 参数，`x is not None` 的真分支与 `x is None` 的假分支
可将接收者收窄至签名处的唯一类 `T`。支持反向比较与提前退出。`==`、`!=` 和多类联合不提供这份证据。
见[可空参数与返回注解](../tests/cases/testdata/python/calls/annotated-results/)。

`if` 和条件表达式中的内建 `isinstance(x, C)` 可以约束分支内的接收者，支持 `not` 和 `return`、`raise` 提前退出。
`x` 可以没有类型注解，`C` 需要解析到唯一类。支持导入别名及单层模块限定名。循环条件在每次测试成功的路径上提供证据。多类元组和自定义谓词不提供该证据。
见[控制流与类型收窄](analysis.md#控制流与类型收窄)。

Scope/Binding 区分签名表达式与函数体：参数类型、默认值、返回注解在外层作用域读取，
参数名及函数体局部赋值仅影响函数体。嵌套签名仍受外层函数的真实绑定约束。
普通、带类型、带默认值、仅关键字和可变参数遵循同一区分；字符串注解保持字符串边界。
方法和推导式主体的词法查找跳过类体。推导式最左边的 `for` 在外层环境求值其可迭代对象，
其余子句和结果表达式使用推导式的局部绑定。

推导式的循环变量留在内部，`:=` 的目标绑定到最近的非推导式作用域。
例如 `[(run := local) for item in items]` 出现在函数内时，后面的 `run()` 读取函数局部变量。
只有单一绑定、右侧为具名值且有函数证据时，才沿该赋值产生 `constrained` 调用候选。
生成器表达式仍决定名称归属，但创建生成器不证明赋值已执行。推导式分析不判断迭代次数或循环路径的可达性。

函数与 Lambda 的位置参数默认值从末尾对齐，仅关键字参数的默认值按原槽位配对。
默认值在创建函数时求值，Lambda 函数体里的调用仍保留延迟执行缺口。
函数体内的 `global` 将读写重定向到模块，`nonlocal` 指向最近的外层函数绑定。
先收集作用域内的绑定，再处理指令，允许外层赋值位于内层函数定义之后。
捕获仍指向同一份外层存储。动态重绑定和执行顺序不在这个模型中。
实例首参数、显式类型及局部实例初始化可定位类方法。类构造调用指向 Class。
无装饰器的实例方法中，未标注且未被重新赋值的首个位置参数按所属类推导类型，参数名可以自定。
[传递绑定方法](../tests/semantics/python_sdk_flow_test.go)时，`submit(worker.run)` 对 `run` 产生 `reads`。
直接调用 `worker.run()` 复用同一次成员选择，依据为 `receiver_binding`，继承的方法仍用 `inherited_method`。
函数形参的具名类型在签名位置绑定，可引用本地类、导入别名或模块别名下的类；缺少该类的源码时保留调用诊断。
接收者未知时仅在同模块按方法名提出候选，运行时 MRO 不在查找模型内。

具名基类复用模块绑定，唯一可证明目标为 exact，绝对导入或多个来源仍为 constrained；
动态基类表达式和缺少目标产生局部诊断。

### 单文件语句事实

`Facts.Statements` 保留语句顺序、作用域和受限表达式词汇。前端据此生成 `StructuredFlow`，调用方仍可读取语句来解析搜索路径。
Python 的 `/` 和 `+` 保留为 `binary_operator`，按源码顺序提供两个操作数。单行字符串的 `Text` 使用解析后的值，路径求值由调用方决定。
参数目标只保留绑定名，默认值独立保留在函数 prelude；注释和普通字符串内部文本不消耗上下文展开预算，
字符串插值仍保留可执行表达式。单文件上下文展开达到数量或深度上限时报告 `context_limit`，
独立提取的声明、导入和结构化控制流仍可用于分析。
import 事实保存绑定名及语句挂靠。结构是语言中立的，当前只有 Python 捕获，未实现的语言为空。
图消费侧读取绑定后的节点与关系。测量边界见 [Python 仓库评测](corpus/python.md)。

## JavaScript / TypeScript / TSX

### 模块绑定

[TypeScript Go SDK](../internal/language/adapters/ecmascript/syntax.go)解析 JS、TS 和 TSX 的模块语法，
从 AST 取得导入路径、别名、类型空间限制和导出修饰符。字符串转义由 SDK 解码，证据保留原文的 UTF-8 字节范围。
混合文件按名称位置关联同一 SDK 提供的声明，避免注释改变声明边界或将初始化表达式内的声明误当作导出。
[转导出测试](../tests/semantics/module_bindings_test.go)验证类型通配符可以转发类型，不能授予运行时调用目标。
文件以 Module 组织顶层声明；具名、default、namespace import 及显式 re-export 链连接已加载目标。
显式导出优先于星号转导出，星号转导出不传播 default。循环和重复路径由[模块导出表](analysis.md#模块导出表)统一求解。
TypeScript 允许类型和值共用一个导出名。例如导出 `interface load` 和 `const load = fetch` 时，
导入方的 `arg: load` 使用接口，`load()` 经函数别名调用 `fetch`。`Parameters<typeof load>` 查询值的类型，
保留指向值声明的 uses_type。纯类型导入允许这种查询，不能为调用提供函数值。

相对路径支持 index 文件。没有显式映射时，单独的 `.` 和 `..` 分别查找当前目录和父目录的 index 文件。
例如 `pkg/view.ts` 从 `.` 导入时可以解析到 `pkg/index.ts`，不会误连到同名的 `pkg.ts`。
TypeScript/TSX 引用的 .js、.mjs、.cjs 文件缺失时，会尝试对应的
.ts 或 .tsx、.mts、.cts 源文件。显式映射和现有文件优先，多个匹配来源保留 constrained。
提供 package.json 时，用唯一包名查找自引用、跨包导入和子路径。优先使用 exports 字符串或
精确子路径的字符串入口。未声明 exports 时支持 main、module、缺省 index 和包内子路径。
同名多包、条件分支、未公开的子路径和包外路径不选择目标。静态入口映射的依据为 `package_entry`。

TypeScript Go SDK 直接解析 `tsconfig.json`，支持 JSONC 注释和尾逗号。Partial Compilation 只向配置解析器
提供当前配置文档。显式指定快照内的相对路径 rootDir 和 outDir 后，可以把缺失的输出路径映射回源码。
例如 `tests/a.mjs` 导入 `../dist/index.js`，在 rootDir 为 src、outDir 为 dist 的项目中可绑定
`src/index.ts`。TypeScript Go SDK 匹配 include、exclude 和输出扩展名，包括多层目录模式
`src/**/public/**/*` 与 `jsx: preserve`。显式 files 优先于 exclude。只查询快照内的候选路径，
声明文件不产生运行时输出。已有文件优先，
多个候选、noEmit、仅输出声明、合并输出或继承配置时不推断。依据为 `typescript_output`。
两类映射的置信度上限均为 constrained，沿重导出传递。显式导入映射优先于自动推断。
不求值 tsconfig alias、CommonJS 导出表达式和动态属性，
namespace 转导出的嵌套属性仍可能未解析。Module 不证明 ESM/CommonJS 运行时加载模式。

对于 `const {run: start} = await import("./api")`，在解构键 `run` 的位置沿模块导出和转导出查找声明。
`start` 保留为局部绑定。在 TypeScript 和 TSX 中，若该成员唯一绑定到导出函数，
`start(...)` 可以沿这条绑定取得调用目标和回调签名。
模块命名空间可以先保存在 `const` 中，再通过静态键解构。
例如 `const [, api] = await Promise.all([other, import("./api")])` 后的 `const {run} = api` 也能定位到同一声明。
只按未被遮蔽的 `Promise.all` 和数组字面量的已知位置建立关联。空位占用下标，展开项及其后续位置不推断。
非字面量路径、可变别名、计算键、默认值和剩余绑定不提供这种依据。

TypeScript 和 TSX 中的 `import("./api").Profile` 只在该使用位置选择模块导出的 `Profile`，
可以沿转导出找到声明，不在当前作用域引入同名绑定。模块或导出缺失时保留导入与使用位置。
`typeof import("./api")` 保留模块依赖；对 `import("./api").Models.Profile` 这样的多级限定名，
保留模块依赖并报告未支持的限定名，避免误连到当前文件的同名声明。

### 可见性与类型关系

[作用域分析](frontend.md#单文件作用域分析)区分函数、块、catch 与循环作用域。
`let` 和 `const` 保留所在块的绑定，`var` 跨过普通块和循环，止于函数、类静态块、命名空间或模块。
引用与调用共用绑定索引。局部箭头函数能成为调用目标，即使模块内还有同名函数。
TypeScript 的接口和类型别名提供类型，函数、变量和参数提供值，类和枚举可同时提供两种含义。
`type T = typeof load` 使用 SDK 的 TypeQuery 选择值声明。本地 `load` 保留 `reads`，
导入的 `load` 通过 `uses_type` 指向原始值声明。`import type` 和 `export type` 允许这类查询，
运行时的 `typeof load` 与 `load()` 仍需值导入。循环转导出复用同一份导出表，
多条路径指向同一声明时合并，指向不同声明时保留受约束的候选。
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
[函数参数和 `for…of` 声明](../tests/cases/testdata/typescript/properties/binding-reads/)也按写出的键记录读取。
在 `jobs.map(({ owner: { name } }) => name)` 中，checker 先确定回调参数的类型，再按各层解构模式定位
`owner` 和 `name` 的声明。不同重载对回调参数类型有分歧时，不能凭其中一个签名选定来源。
纯类型签名、数组位置和 `...rest` 的局部名称不产生具名属性读取。

TS / TSX 的成员读写从接收者向前追溯参数、变量、属性与具名函数返回值的显式类型。
`this.job.run()` 可以沿当前类的实例字段、私有字段或构造器参数属性定位 `run`。
箭头函数保留外围 `this`，普通嵌套函数建立新绑定，静态成员使用类值。
[接收者绑定](analysis.md#接收者绑定)支持显式 `this` 形参、上下文签名和对象方法。
未合并的接口可以通过单个未遮蔽的 `Pick` 或 `Omit` 基类型继承过滤后的属性。
目前不推导 `ThisType<T>` 或 `call`、`apply`、`bind` 对接收者的影响。
普通构造器参数只提供局部绑定，带可见性或 `readonly` 等修饰符的参数同时声明类字段。

三元表达式和 `??` 两侧都有类型证据时，可以用共同类型或联合类型继续查找成员。若一侧为 `null` 或未遮蔽的 `undefined`，
另一侧可以提供类型。未知分支不会被当成空值。未遮蔽的 `InstanceType<typeof C>` 需要唯一的类值，
其中 `C` 可以来自已解析的动态导入解构。异步函数返回对象、数组或回调时，先解析注解或上下文签名，再解开外层 `Promise`。
简单赋值和逻辑赋值可从变量、形参和静态成员的声明获得[上下文类型](analysis.md#上下文类型)。动态键和算术赋值不提供回调契约。[跨文件用例](../tests/semantics/projected_receivers_test.go)同时检查 O1 与 O2。

类型名在注解所在的作用域绑定，可沿导入及转导出定位。SDK binder 将同一文件内的多个接口声明绑定到同一符号时，适配器按名称位置记录声明组，它们共同提供成员。
返回的匿名箭头函数也可以从参数注解推导接收者类型，例如 `(ctx: Context) => ctx.item.save()`。
没有显式注解的简单参数可从默认值表达式推导类型，例如 `function run(item = load())`。
显式注解即使无法解析也优先于默认值。默认值提供静态类型线索，不能证明调用者省略了实参。
[跨文件示例](../tests/semantics/receiver_values_test.go)同时验证参数遮蔽和 Go 容器元素的读写位置。

支持 `const` 别名，也可沿函数、实例方法、静态方法和 getter 的显式返回类型继续查找成员。类型别名按定义位置展开，循环引用没有类型依据时停止。

JS / TS / TSX 的 checker 在调用点推导返回类型。返回值本身作为函数调用时，适配器还要沿[可达的返回表达式](analysis.md#返回值来源)追踪实际函数。

JS / TS / TSX 对 `const` 函数别名沿初始化位置追踪，支持连续别名、值导入和转导出。
例如 `const load = fetchItem` 后的 `load()` 读取局部变量，同时以 `callable_binding` 为依据调用原函数，
精度最高为 `constrained`。同一函数内的静态成员读取、对象解构和嵌套属性按[读取位置](analysis.md#属性中的函数值)
追踪来源。指向同一对象的稳定别名共享写入，已复制的函数保留复制时的目标。
对[跨函数调用](analysis.md#跨函数值流)，所有已观察到的实参都必须有稳定来源。
[工厂返回的函数](analysis.md#返回值来源)按调用点代入实参。这两类调用证据为 `speculative`。
未赋值的路径、未知写入、缺少来源的参数、纯类型导入和循环别名无法提供完整的函数目标证据。
[函数值绑定](analysis.md#函数值绑定)说明调用点如何追踪值的来源。

TS / TSX 的 [控制流分析](analysis.md#控制流与类型收窄)覆盖 `if`、三元表达式、`&&`、`||` 和 `??` 的短路路径，以及 `return` 和 `throw`。
`??` 与解构默认值的右侧只在需要时执行。它们的条件不能用作左侧的真值判断。
局部变量或参数通过 `instanceof` 检查后，可在匹配路径读取实例字段或调用方法。重新赋值会使旧类型证据失效。
依赖声明扩展标准库接口时，若构造器仍由标准库唯一提供，`instanceof` 的收窄依然有效。
例如依赖扩展了 `Error` 接口，`err instanceof Error` 分支内的 `err.message` 仍属于标准库。
若依赖同时声明同名构造器值，不能仅凭接口合并确认其来源。参见[构造器来源测试](../semantics/typescript/tsgo/provider_test.go)。
在 `if (x instanceof Holder) { const h = x; h.job.Run() }` 中，`h` 继承该读取位置的类型。
若 `Holder.job` 的声明类型为 `Job`，[联合推导](analysis.md#固定点求解)可沿字段或有返回注解的方法找到跨文件的 `Job.Run`。
未被遮蔽的 `Array.isArray(value)` 可将显式 `unknown` 收窄为 `unknown[]`。检查支持局部变量、参数和静态成员路径。
证据只对通过检查的路径生效。重新赋值会清除该变量的证据，成员写入会清除该根变量上的成员路径证据。
同名的块级变量独立追踪。`while`、`do … while`、`for`、`for … in` 和 `for … of` 支持循环回边与无标签的 `break`、`continue`。
带标签的语句、异常处理和延迟执行的函数体不继承路径证据。普通 JavaScript 也使用控制流和到达定义核对函数值与成员写入。
见[分支、函数候选与 JSX 用例](../tests/semantics/typescript_flow_test.go)。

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
显式调用 `create<Row>(value)`、泛型方法和别名链使用同一套[形参替换](analysis.md#泛型实例化)。
方法自身的类型参数优先绑定自己的显式实参。参数仍未确定时，仅停止依赖该参数的推导。
TypeScript 和 TSX 的 `T extends Entity` 为成员访问提供[类型参数上界](analysis.md#泛型上界与成员查找)。
可调用声明优先复用 SDK 签名，类、接口等声明从类型参数的 `constraint` 提取同一种事实。
`T = Entity` 只声明默认值。无上界的类型参数自身不提供成员，`T & Entity` 仍可使用 `Entity` 的成员。

省略类型实参时，TypeScript 和 TSX 支持从位置确定的值实参做[泛型实参推导](analysis.md#泛型实参推导)。
支持直接形参 `T`、数组、Promise、可迭代层、元组槽位和身份一致的泛型应用，如 `Box<T[]>` 和 `Map<K, T>`。
对象类型字面量、其别名和具名接口可通过属性提供约束，如 `{ choices: readonly T[] }`。支持嵌套属性和简写实参。
数组元素、属性和非泛型回调的返回类型可以组合推导。例如 `readonly { load: () => Promise<T[]> }[]`。
具名接口也可通过唯一的非泛型方法签名 `load(): Promise<T[]>` 提供相同的返回约束。
回调的形参直接使用同一类型参数时，优先从独立来源推导该参数。见[跨文件用例](../tests/semantics/type_arguments_test.go)。
checker 在调用位置推导签名的类型实参。接口有基类型时，直接声明的属性仍能提供约束。
例如 `Extended<T> extends Box<T>` 自身声明了 `item: T`，传入 `{item: row}` 时可以由 `row` 推导 `T`。
同一类型参数从不同的类实参获得冲突证据时，即使结构兼容也不足以确定唯一的方法实现。
从第一个展开实参开始停止位置匹配。当前不从回调函数体猜测类型参数。

[泛型默认实参](analysis.md#泛型默认实参)适用于类型别名、接口、类、函数和方法。
`Box<T = Row>` 可以省略全部类型实参，`Task<T, U = T>` 可以写成 `Task<Row>`。
函数调用还会区分未传入的可选参数与已经传入但类型未知的值。无注解的内联回调可以从默认类型获得上下文。
剩余参数和带注解的回调也能提供实参约束。例如对 `first<T = Row>(...items: T[]): T`，
`first(new Other())` 的结果是 `Other`。若传入的值类型未知，不能直接采用默认值。
见[默认实参用例](../tests/semantics/typescript_instantiation_test.go)。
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

SDK 提供类型别名、泛型实参、联合类型分支及字符串字面量。CodeGraph 在类型书写处绑定名称。

未被遮蔽的 `Pick` 和 `Omit` 可以按成员名限制查找。例如 `type Public<T> = Omit<Job<T>, "reset">`
保留 `Job.run` 的契约，排除 `reset`。跨文件别名链上的每一层限制都要满足，置信度最高为 `constrained`。
键可以经过跨文件别名和泛型替换。求值后必须是无转义的字符串字面量或完全由这类字面量组成的联合类型。
例如 `Omit<T, Hidden | "debug">` 需要先解析 `Hidden` 的所有分支。开放的 `string`、未绑定的类型参数、
`keyof T`、循环别名和不完整语法都会停止推导。局部同名声明仍按普通类型绑定。

#### 类型断言与上下文

TS 适配器把下列表达式降为[表达式类型](analysis.md#表达式类型)和上下文约束。

| 写法 | 能够提供的证据 |
|---|---|
| `value as T` | 以 `T` 为结果。TS 文件还支持 `<T>value`。`import("./model").Box<Row>` 的导出名在目标模块解析，实参在使用处解析。 |
| `value satisfies T` | 保留原表达式的类型。内联函数和对象的直接回调成员可使用 `T` 作为上下文，直接书写的固定元组约束保留数组元素的位置。 |
| `value as const` | 在字面量内部保留普通字符串、布尔值和非负安全整数的精确信息，可用于静态键、下标和判别标签。无展开的稠密数组保留固定位置。引用已有值时沿用它的原类型。 |

上述分析不校验断言是否成立，也不检查只读写入。带展开的数组继续按数组元素规则分析。
未被遮蔽的 `Partial<T>` 和 `Required<T>` 调整对象成员的[可选性](analysis.md#成员可选性)，可与 `Pick`、`Omit` 和泛型别名组合。
只调整当前对象的直接成员，不递归改变成员值的内部结构。暂不展开任意映射类型或改写容器层。

#### 类型表达式

TypeScript 和 TSX 将索引访问和未被遮蔽的工具类型映射为[共享类型运算](analysis.md#类型求值)。
局部声明、导入和同名类型参数优先。嵌套运算保留书写顺序，推导结果的置信度最高为 `constrained`。

| 源码 | 支持范围 |
|---|---|
| `T["field"]` | 按无转义字符串字面量选择成员。方法保留签名，属性和 getter 提供成员类型。 |
| `T[0]`、`T[number]` | 按非负十进制整数选择元组槽位或数组元素。`number` 选择数组元素或合并元组的全部槽位。 |
| `Pick<T, K>`、`Omit<T, K>` | 在同一应用位置求出 `T` 和 `K`，按完整的键集合保留或排除成员。 |
| `T extends U ? X : Y` | [条件求值](analysis.md#条件类型求值)支持标量和确定存在的标量字段，包括目标字段可选的情况。被检查项为直接形参时对联合分配，单元素元组 `[T] extends [U]` 整体比较。只读取选中分支。 |
| `Extract<T, U>`、`Exclude<T, U>` | 按 `U` [筛选 `T` 的分支](analysis.md#联合类型筛选)。支持字符串、数字、字面量及由这些类型组成的字段条件。 |
| `Parameters<F>` | 从具名函数、方法或函数类型取得有序参数元组。未知参数保留位置。 |
| `ReturnType<F>` | 获取签名结果或已有返回值分析能证明的函数结果。 |
| `Awaited<T>` | 解开连续的 Promise 和 PromiseLike 层，对联合类型分别求值。数组内部的 Promise 层保留。 |
| `NonNullable<T>` | 延续成员查找对 `null` 和 `undefined` 的处理。此结果不能证明运行时值一定存在。 |

条件类型暂不支持 `infer` 模式匹配或完整的结构可赋值性检查。显式 `never` 和互斥的必选判别字段按[空类型规则](analysis.md#类型归约)处理。
项目 checker 使用内嵌的 ES2023 声明和显式提供的依赖求值。仅凭迭代能力无法推导 `T[number]`。

#### 联合与交叉类型

TypeScript 和 TSX 的成员选择先解析完整的接收者类型，再按操作检查各分支。

| 接收者 | 成员规则 |
|---|---|
| `A & B` | 收集提供该操作的组成类型的声明。例如 `Client & { close(): void }` 可同时访问 `Client` 的成员和 `close`。 |
| `A \| B` | 所有分支都必须支持本次操作。只有一方声明的成员需进一步收窄才能使用。 |

若 checker 将读取唯一定位到显式声明的[可选属性](../tests/semantics/typescript_objects_test.go)，
`options.label` 和 `options["label"]` 可产生 `constrained` 的 `reads`。
例如 [Job 和 Task](../tests/cases/testdata/typescript/properties/optional-origin/) 分别通过交叉类型引入同一份 `Options.label`，
因此从 `Job` 或 `Job | Task` 读取 `label` 都能找到该声明。JavaScript 读取 TypeScript 导出的对象时沿用此规则。

对显式声明的可选数据字段，`job.label = "done"` 和 `job["label"] = "done"` 可以产生 `constrained` 的 `writes`。
默认 checker 须在非联合接收者上定位到唯一可写的仓内声明，并确认右值类型可赋给该字段。
只读字段、映射产生的可选键、回调字段、复合赋值以及类型为 `any` 或 `unknown` 的右值保留缺口。
写入关系只记录这次赋值的目标，后续读取仍需独立判断值是否存在。

映射类型中的可选属性也能保留字段来源。例如在 `Partial<Job>` 上读取 `label`，或在
`Readonly<Partial<Pick<Job, "size">>>` 上读取原本必选的 `size`，checker 必须将映射属性和原始符号
关联到同一个字段声明。仓内字段产生 `constrained` 的 `reads`，依赖声明只提供外部来源。
不同声明提供同名属性、键被重命名或键范围仍未确定时，不据此选择目标。
这份证据只说明声明位置，无法保证运行时一定有值，也不用于推导写入或回调目标。

默认适配器可为 `x.id` 保留多个[普通属性来源](../internal/language/adapters/ecmascript/tsprogram/tscall_properties.go)。
各分支的 `id` 都须是不可调用且可定位的仓内属性。对于[含可选字段的联合类型](../tests/cases/testdata/typescript/properties/union-origin/)，
每个分支都显式声明了该字段时，读取会分别指向这些声明。按必选判别字段收窄后，只保留选中分支的声明。
缺少字段的分支不能靠其他分支的同名声明补齐。写入 `x.id = value` 还要求每个属性都必选、可写且能接受 `value`。
这些来源只用于 `reads` 和 `writes`。仅凭静态类型解析仓内方法调用时，checker 必须在使用点选中唯一的方法声明。
[对象类型字面量中的方法签名](../tests/cases/testdata/typescript/calls/type-literal-method/)与接口方法遵循同一规则。
例如 `type ManagedJob = Job & { close(): void }` 中，若只有字面量声明了 `close`，
`job.close()` 的 `calls` 边指向这份签名，置信度为 `constrained`。同名重载缺少唯一声明时保留未知。
例如 `tag.value` 的两个分支各有自己的 `save` 时，`tag.value.save()` 缺少唯一目标。
[按判别字段收窄](../tests/semantics/checker_projection_test.go)后可以指向所选分支的方法。
对于 `get().item?.save()`，如果返回值由 `{item: value}` 和 `{}` 两种字面量组成，
checker 为缺失分支补出的 `undefined` 没有独立的属性声明。`reads` 只指向真实的 `item` 键。
同理，显式参数 `box: Alias<T>` 的直接字段可以有确定的声明，字段类型 `T` 仍可能未知。

实际赋值可以提供比联合类型更具体的证据。例如局部变量在两个分支分别接收 `new A()` 和 `new B()`，
[到达定义](analysis.md#到达定义)能区分这两个构造位置时，checker 分别核对两份方法声明和本次实参。
两条路径都成立才发布各自的目标，共用的继承方法只发布一次。参见[构造与分支用例](../tests/semantics/tsflow_test.go)。

联合类型中的 `null` 和 `undefined` 沿用可空访问规则。例如 `current()` 返回
`Catalog | undefined` 时，`current()?.find()` 可以依赖 `Catalog.find`。
其他分支必须全部解析，`A | Missing | null` 不能仅凭 `A` 确定目标。
同名成员按读取、写入和方法调用分别选择。读取或传递方法产生 `reads`，通过可追踪的别名调用该方法才产生对应的 `calls`。
TS / TSX 中，局部变量或参数上的普通类方法和接口方法可以重新赋值。写入保留声明位置，
后续调用需要独立的[函数值证据](analysis.md#属性中的函数值)。赋值给 setter 仍按访问器处理。
TS / TSX 的[方法值与调用签名](analysis.md#方法值与调用签名)保留接收者类型实参，支持直接复制、解构和跨文件导出。
函数类型的参数、属性和 getter 返回值可以提供回调上下文和调用结果。单凭签名无法确定实际被调用的声明。
分支汇合时，先按各自的接收者和调用点实例化签名，再合并所有已知的返回结果。某条路径缺少结果时，整个调用结果保持未知。
调用目标按声明去重。任一路径缺少目标时，不发布部分候选。默认参数的初始化表达式只提供类型信息。

例如 `Box<T>` 有成员 `item: T`，`x` 的类型为 `Box<A> | Box<B>`。
`x.item` 只依赖一份 `Box.item` 声明，下一次查找仍使用 `A | B`。
若组成类型都有数组或 Promise 外层，先按顺序取元素或等待结果，再在对应的组成类型上查找。
成员返回类型缺乏证据时，保留已确定的成员依赖，在下一跳停止。

#### 联合类型的条件收窄

TS / TSX 使用 checker 在读取位置保留的分支。例如 `A.kind` 为 `"a"`，`B.kind` 为 `"b" | "c"` 时，
`if (x.kind === "b" || x.kind === "c") return` 之后，TypeScript Go SDK v7.1.2 仍保留 `A | B`。
将 `"b"` 和 `"c"` 分成两个独立的联合分支时，checker 可以逐个排除它们，留下 `A`。
[判别字段用例](../tests/semantics/typescript_flow_test.go)分别检查这两种声明。

对[可空接收者](../tests/cases/testdata/typescript/properties/nullable-receiver/)，
`ticket: Ticket | null | undefined` 经过 `if (!ticket?.seat) return` 后，checker 在读取位置只保留 `Ticket`。
即使 `seat` 是可选属性，`ticket.zone` 和 `ticket["seat"]` 也能指向 `Ticket` 中的声明。
若条件允许接收者为空，或后续写入使原先的收窄失效，则不能沿用该结论。
当去掉空值后仍有多个对象类型时，[可选标签](../tests/semantics/typescript_filtering_test.go)无法单独证明某一分支。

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
见[跨文件用例](../tests/semantics/typescript_flow_test.go)。

`typeof` 与固定字符串的相等、不等比较支持两种操作数顺序，也支持 `switch (typeof x)`。
适配器把 `"object"` 映射为普通对象、数组和 `null`，
把 `"function"` 单独处理。其余有效标签为 `"string"`、`"number"`、`"boolean"`、`"bigint"`、`"symbol"` 和 `"undefined"`。
`Array.isArray` 只允许数组。以上规则与空值检查共享[运行时类别](analysis.md#运行时类型检查)。
动态标签不能提供类别证明。检查 `typeof x.item` 约束该路径的值，不推断整个对象的身份。

在同一执行体内，未标注类型的 `const` 可以保存单个测试，例如 `const other = x.kind !== "a"`。
`if (other) return` 后仍可用 `x.kind === "a"` 收窄。支持连续别名、取反、真值、属性存在性、
字面量比较、空值、`typeof` 和 `Array.isArray` 检查。可变绑定、带类型标注的别名、复合逻辑表达式
以及 `instanceof` 和自定义类型谓词的结果暂不作为条件别名传播。写入和汇合遵守[路径条件规则](analysis.md#控制流与类型收窄)。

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
`finally` 在退出前执行，清理时发生的跳转可以替换待处理的返回或异常。详见[异常控制流](analysis.md#异常控制流)。
见[分支、循环与跳转](../tests/semantics/typescript_flow_test.go)及[跨文件返回值](../tests/semantics/typescript_discriminants_test.go)。

`if (r.ok)` 产生 `Truthiness` 条件。对必选的布尔字面量标签，真路径排除 `false`，假路径排除 `true`。
宽泛的 `boolean`、可选成员及非布尔值保留可能性。取反、短路、提前退出都沿用共享的路径条件。

局部变量、参数和静态成员路径支持[空值收窄](analysis.md#空值收窄)。
`if (item)` 的真分支排除两种空值。假分支还可能是 `false`、零或空字符串。
`item != null` 排除 `null` 和 `undefined`，`item !== null` 仍允许 `undefined`。
比较两侧可以交换，同名局部变量遮蔽全局 `undefined` 时不使用内建语义。
`if (item?.ready)` 能证明 `item` 存在，`if (item?.ready === undefined)` 则不能。
显式空值分支可以分别筛选。类型注解的 `Nullable` 标记合并记录两种空值，单一严格排除无法消除整个标记。

`"value" in r` 产生 `PropertyPresence` 条件。当至少一个已知分支声明了该属性时，
对成员列表完整的接口和对象类型，真路径排除未声明该属性的分支，
假路径排除必选该属性的分支。可选属性在两边都可能出现。
接口的继承链能完整解析时，`in` 和[条件类型](analysis.md#联合类型筛选)都考虑继承属性。
同一符号的多个接口声明可以共同提供完整属性表。若基接口无法解析、存在继承环或开放索引，
[适配器](../internal/language/adapters/ecmascript/tsprogram/guards.go)不能凭属性缺失排除该分支。
在 `Meta & (Success | Failure)` 中，若只有 `Success` 提供该属性，真路径保留 `Meta & Success`。
多个交叉项都可能提供该属性时，无法唯一确定来源。测试只接受静态字符串键，动态键不参与筛选。

复合类型产生的成员证据最高为 `constrained`。分析不检查完整的赋值兼容性。

#### 局部值的来源

TS 和 TSX 中，无注解的 `let` 可通过初始化和后续简单赋值获得[局部值流](analysis.md#局部值流)证据。
读取时沿可达写入追踪别名、构造、调用、`await` 和成员等已建模表达式。显式注解和上下文提供的声明类型优先。
解构声明引入新绑定，解构赋值可能覆盖已有值。数字自增、自减和算术赋值可以[保留数字类型](analysis.md#表达式类型)。
`cache ??= load()` 的表达式结果合并缓存中已有的非空值和右侧结果。
例如 `const [, row] = await Promise.all([other(), cache ??= load()])` 中，`row` 对应第二个输入位置。
若缓存和新值的 Promise 载荷来自两个结构相容的类，checker 可能只保留其中一个类型。
[适配器](../internal/language/adapters/ecmascript/tsprogram/tuple_sources.go)分别核对缓存的非空值和新写入的值，
两者都能证明 `row` 上的方法调用时，才保留各自的目标。
这里保留表达式的结果类型，后续独立读取仍遵循局部写入规则。
其他复合赋值、跨函数改写和 `var` 提升不提供这项推导。
局部写入不证明其他模块读取可变导出时的值。

箭头函数和函数表达式可以在创建处建立[闭包捕获](analysis.md#闭包捕获)事实，嵌套闭包沿词法作用域找到存储所属的函数。
提升的函数声明不能用声明所在位置推断创建时的值。参数默认值、解构赋值和循环目标都可能改写外层绑定。
`for (const [k, v] of items)` 每轮引入新绑定，保留无关的外层写入。`for ([k, v] of items)` 会覆盖已有绑定。

#### 跨模块的值类型

TS 和 TSX 的 `const` 声明在公共图中仍为 Variable。绑定不能重新赋值，因此导入方可以读取
[声明类型](analysis.md#声明类型)。对象的属性仍可修改，`client.label = value` 可以产生写入依赖。
具名、默认、重命名、转导出、命名空间的静态成员和已绑定的动态导入解构都可以指向同一个声明。

显式注解优先。缺少注解时可沿已支持的初始化表达式推导，例如不可变别名、构造调用和工厂函数结果。
调用方的同名类型不会改变注解含义。导入的 `let` 和 `var`、仅类型导入、歧义出口和缺失的目标不提供此项证据。
只消费本轮材料中的声明，包清单用于模块定位。

#### 对象字面量

TypeScript 和 TSX 将对象表达式交给[结构类型的成员查找](analysis.md#对象字面量)。
`{ item: row }` 保留右侧表达式，`{ row }` 按书写处的词法绑定读取 `row`。
两种写法都保留属性键的位置，后续读写指向该键。只有属性读取证据时，`obj.fn()` 仍需独立解析调用目标。
支持嵌套对象、普通标识符键、无转义的字符串键和已有方法声明。
表达式可以通过返回值、解构、数组回调和泛型实例化继续传播。显式类型注解优先。

直接参与同一次类型推导的对象字面量可通过[属性拓宽](analysis.md#缺失属性与类型拓宽)共享可选键。
可选链 `?.` 的接收者、`??` 左侧继续贡献的值、非空断言 `!` 和 `NonNullable<T>` 共享排除空值的运算。
例如 `const x = flag ? {item: row} : {}` 中，`x.item?.save()` 沿存在的属性继续查找。
[语义用例](../tests/semantics/typescript_objects_test.go)同时检查属性位置、调用位置和跨文件依赖。

展开按源码顺序覆盖。可以沿对象字面量、成员集合完整的接口和内联对象类型查找。
计算键、未知展开或同名可选属性可能遮蔽此前的写入，但不会影响后续的直接写入。
直接推导的对象字面量分支可以只在部分路径上提供该属性，展开源为 `null` 或 `undefined` 时也不写入属性。
例如 `{item: first, ...(flag ? {item: second} : {})}` 的 `item` 可来自两处。
若将空对象改为 `{item: undefined}`，则早先的 `first` 一定被覆盖。
其余联合类型仍要求各分支一致地提供或缺少该属性。
默认适配器按[读取位置](analysis.md#属性中的函数值)追踪稳定别名上的写入，展开时按当时的值复制属性。
动态键、未知展开和无法确定执行顺序的写入可能使来源失效。

#### 其他接收者类型

显式构造实参随实例传递，`new Repo<Row>()` 的成员可以在 `Row` 的绑定下继续实例化。
对于 `const store = new Store()` 和类中的 `readonly store = new Store()`，在初始化位置解析构造器。
只有唯一定位到 Class 时，才沿实例类型继续查找成员，置信度最高为 `constrained`。
例如其他文件里的 `session.store.list()` 可以据此关联到 `Store.list`。
显式类型注解优先，即使注解暂时无法解析，也不使用初始化表达式覆盖它。
可变字段和静态字段不通过初始化值推导实例成员。只读实例字段也保留 `new Map` 和 `new Set` 的构造位置。
构造函数直接改写字段时，初始值无法证明后续读取的类型。写入 `this.#name` 只影响该私有字段，
写入无法确定键名的 `this[key]` 会让其他只读字段的初始值也失去证明力。

参数、属性和返回值中的内联对象类型以定义文件和语法范围区分，只有直接成员参与查找。
按外层到内层记录数组（包括 `readonly`、`Array`、`ReadonlyArray`）和 `Promise`、`PromiseLike`。
例如 `Promise<Item[]>` 先 `await` 再取下标，`Promise<Item>[]` 则先取下标再 `await`。
同名声明或泛型形参遮蔽内建容器名时，停止这条推导。

#### 索引签名

TS 与 TSX 支持内联对象和无继承、未合并接口中的 `[key: string]: T` 或 `[key: number]: T`。
未被遮蔽的 `Record<string, T>`、`Record<number, T>` 与完整的字符串字面量键集合也会生成[索引签名](analysis.md#索引签名)。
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
[跨文件测试](../tests/semantics/typescript_signatures_test.go)覆盖 TS、TSX 和两档依赖分析。

#### 外部接收者

在 TS / TSX 中，已绑定到仓外导入的类型标注和构造表达式提供接收者来源。
默认 checker 沿类型别名、未改写的局部常量、具名函数的显式返回类型和数组元素追溯到本轮绑定的导入位置。
这只能解释当前成员的来源，不创建外部声明，也不为下一跳提供返回类型。例如 `c.send().next()` 中，`next` 仍需独立证据。
当外部类型与仓内对象类型交叉时，checker 可单独查询显式写出的对象类型，保留其中的仓内字段。
`Client[]` 的 `push` 由数组模型判断，取出元素后才使用 `Client` 的来源。
联合类型的各个分支都指向仓外时才能这样归类。缺少项目清单的普通包名、
被遮蔽的导入、显式映射到空目标的导入，都不足以推导外部接收者。
见[外部接收者及重新绑定测试](../tests/semantics/semantic_environment_test.go)。

#### 声明环境

需要解释宿主 API 或包的返回类型时，可在构图前用[生成器](../semantics/typescript/declarations.mjs)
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
- 源码、仓内清单和显式导入决定仍由构图方提供。[仓内入口](compiler.md#编译器提供的接收者类型)随每轮构建重算。
  生成器不会复制完整的 `tsconfig`。同一组件的库和摘要共享组件根。

`TypeScriptLibrary` 为内置 checker 提供已选中的声明和包清单。`Files` 只接受相对路径的
`.d.ts`、`.d.mts`、`.d.cts` 和 `package.json`。`Roots` 必须指向其中的声明。
每个文件、根入口、路径映射及其目标与声明摘要共用 `MaxEvidence` 预算。
这些材料只用于证明符号来源与类型，图中只发布接纳的 Document 和仓内依赖。
第三方调用不会创建外部图端点，证据不足的调用保留诊断。
[联合分析测试](../semantics/typescript/tsgo/project_test.go)同时核对外部成员、仓内属性读取、跨文件调用和同名变量遮蔽。
自定义 `TypeScriptProvider` 自行管理输入，不能与 `TypeScriptLibrary` 同时指定。

**第三方函数属性。** 对 `factory().send(data)`，checker 必须在第三方声明里找到必需属性
和唯一、与实参相符的调用签名。有限映射生成的属性（如外部类型别名里的 `Record<Keys, Handler>`）
通过映射对应的别名验证来源。开放索引、可选属性和联合接收者不使用这条规则。
适配器沿 `const` 别名、单个返回表达式的函数声明、条件表达式和 `??` 查找工厂结果。
所有分支均须来自依赖调用。仓内包装函数有属性赋值或删除时保留不确定性。
见[静态分析的边界](static-analysis-limits.md#第三方接口与仓内实现)和[回归用例](../semantics/typescript/tsgo/callable_property_test.go)。

**重载解析。** 需要完整参数类型或泛型约束时，通过 `TypeScriptLibrary` 给 checker 提供声明文件。
只传 `TypeScriptDeclarations` 时，默认适配器把支持的摘要签名按记录顺序写入本轮虚拟声明，由 checker 选择签名并实例化。
摘要只保留部分输入约束。推导结果说明调用成立时可能返回什么，无法证明实参满足原声明的全部要求。
见[声明文件测试](../semantics/typescript/tsgo/provider_test.go)和[摘要测试](../tests/semantics/declaration_environment_test.go)。

**只使用声明摘要。** 不传 `--environment` 时，输出格式保持不变。

```go
var env codegraph.TypeScriptDeclarations
if err := json.Unmarshal(data, &env); err != nil {
    return err
}
opts.Components = []codegraph.Component{{Root: "app", TypeScriptDeclarations: &env}}
```

`Root` 限定可引入这些声明的 TS / TSX 文档目录，`.` 覆盖没有更深组件的路径。
`NewBuilder` 和 `SetInputs` 交给[适配器](../internal/language/adapters/ecmascript/declarations.go)复制并检查摘要。全局名、模块、导出、类型、成员、单独保存的签名、每条选项约束及每个形参位置各占一项
`MaxEvidence` 预算，与已有模块和导入映射合计。更换摘要后可复用提取的 Facts 重新构图。
显式导入映射、仓内包和词法遮蔽优先。外部声明不会成为仓内图的节点或关系端点。

例如 `bridge.ts` 从 `"tools"` 转导出 `create as build`，使用方和转导出方均须在摘要范围内才能沿该路径识别外部绑定。
仓内模块仍保留导入依赖和别名位置。同一语句中其他导入项独立解析。
纯类型路径允许注解和 `typeof` 类型查询，不能据此推导运行时调用。来源冲突、名称缺失或无法枚举的外部星号导出
保留诊断。见[转导出测试](../tests/semantics/declaration_environment_test.go)。

[适配器](../internal/language/adapters/ecmascript/environment.go)按文档限制全局名和模块导出的可见范围。
`Root: "app"` 包含 `app/view.tsx`，不包含 `application/view.tsx`。JS 文档不使用 TS 声明摘要。
只传摘要时，[默认适配器](../internal/language/adapters/ecmascript/tscall_summary.go)按需生成内存中的 `.d.ts`，让同一轮 checker 查询外部类型、属性、构造结果、函数和方法的参数及返回值。
没有形参记录时，已知返回值仍可使用，不能据此断定调用只接受零个实参。转换和查询计入 `TypeSteps`。

SDK 的路径映射对整个 Program 生效，无法按导入文件限定摘要。[编译器宿主](../internal/language/adapters/ecmascript/tsprogram/program.go)在绑定前按文档和源码位置核对静态导入，只将获准的模块名指向私有声明。
全局名还须有外部来源、没有词法遮蔽且与源码拼写一致。宿主只为独立引用和对应声明设置私有标识，保留属性名、对象简写的键、原始源码和字节位置。
例如在 `Root: "app"` 下，`app/use.ts` 可使用 `tools` 的摘要，同名导入出现在 `other/use.ts` 或 `app/use.js` 时，不会取消前者的直接导入证据，也不会把摘要授予后两者。
动态导入、命名空间绑定和星号转导出不提供这条证明。具名的纯类型转导出还要求本轮参与查询的文档都能使用该模块摘要。
见[混合文档与接收者测试](../tests/semantics/tscall_test.go)。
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
默认适配器在虚拟声明中保留接收者的类型参数，由 checker 在使用点[实例化](analysis.md#泛型实例化)。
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
[checker](../internal/language/adapters/ecmascript/tsprogram/callback.go)按调用位置实例化 `T[K]`，保留接收者已有的泛型绑定。
目标须为必选成员，具有唯一来源和单一调用签名。模块命名空间按导出值查找，字符串键本身不产生调用边。

这条规则要求单一工厂签名、两个位置实参和不含转义的非空字符串键。也支持标准库
`Extract<T[K], (...args: any[]) => any>` 对可调用成员的筛选。更窄的条件、展开、显式类型实参、
动态键和缺少证明的成员不提供这条上下文。旧摘要缺少这两项信息时仍可读取，重新生成后才能启用推导。

[默认适配器](../internal/language/adapters/ecmascript/tscall_summary.go)支持的 `overloads` 记录包括参数数目有上限的非泛型重载组，以及返回第一个类型参数的单一泛型签名。
若另有非空的 `parameters` 记录、含 rest 参数或任一候选无法表示，整组跳过。未记录类型的参数按 `unknown` 处理。
[调用点检查](../internal/language/adapters/ecmascript/tsprogram/tscall_signatures.go)核对 checker 选中的声明、实参数量和可赋值性。
只要另一条签名也适用，就不采用该结果。交换声明顺序不能消除歧义。见[冲突与别名测试](../tests/semantics/tscall_test.go)。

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

见[声明环境测试](../tests/semantics/declaration_environment_test.go)。

#### 标准库类型模型

[语义环境](compiler.md#语义环境)与项目查询共用 [TypeScript Go SDK 宿主](../internal/language/adapters/ecmascript/tsprogram/program.go)和编译选项。
[适配器](../internal/language/adapters/ecmascript/builtins.go)在空源文件上查询内嵌 ES2023 声明，进程内只缓存三类独立于项目的事实。

- 全局名称所在的类型空间和值空间。比如 `Record` 可用于类型位置，调用 `Record()` 仍需要值绑定。
- `Map`、`ReadonlyMap`、`Set`、`ReadonlySet` 各自的形参数量，用于[校验声明摘要](../internal/language/adapters/ecmascript/declaration_types.go)。
- 仅提供接收者时，`string`、`number`、`boolean` 和 `?[]` 的必选具名成员以及成员是否为方法。`?[]` 表示元素类型未知的数组。

项目 checker 按各自快照解析链式调用和重载，直接给出选中的声明或成员来源。
例如 [DataView、TypedArray 和 TypeError 的测试](../semantics/typescript/tsgo/provider_test.go)区分内建属性和方法。
缓存不持有项目源码、SDK 符号或 checker 实例。默认环境不加载 DOM、Node.js 或第三方类型包。

#### 类方法重载

[方法重载示例](../tests/cases/testdata/typescript/calls/method-overloads/)中，`store.add("one")` 返回 `Single`，
`context.store.add(["two", "three"])` 返回 `Batch`。checker 用各次调用选中的签名确定下一次成员访问的类型。
两条 `calls` 边都指向 `Store.add` 的实现，签名仍可单独导航。

前端根据 SDK 符号核对同一类内连续的签名和紧随其后的唯一方法体，组成[声明组](ir.md#声明与符号身份)。
静态方法与实例方法分别处理。接口签名、环境声明和有多个实现的方法不能由这条规则确定调用目标。

#### 回调的上下文类型

> TS / TSX 的这些推导由 SDK checker 完成。以下保留历史设计和回归目标。

箭头函数、函数表达式和对象字面量中的方法可从变量注解、显式返回类型或仓内函数与方法的实参位置
取得[期望类型](analysis.md#上下文类型)。例如 `visit("key", row => row.save())` 先取 `visit` 的第二个形参，
再取回调签名的第一个形参。显式 `this` 不占实参位置。函数类型别名保留定义环境，
`Store<Row>.visit` 的回调参数若直接引用类的类型参数，则在 `Store<Row>` 的应用处绑定 `Row`。
数组规则只用于已证明的数组。仓内类上同名的 `map` 仍按所选方法的签名推导。

[剩余参数](analysis.md#形参位置与剩余参数)支持固定元组、同质数组和 `Parameters<F>` 转发的签名。
例如 `(...args: [string, Row]) => void` 的第二个位置提供 `Row`，`(key, ...xs) => xs[0].save()` 也能读取这个位置。
显式标注的剩余参数保留自身类型。传入展开实参后的位置、类型中的变长元组和需要从多份实参推导的泛型参数包仍保留未知。

`typeof` 查询局部值时，读取词法作用域中唯一绑定的声明类型。例如 `Map<string, typeof rows>`
可以沿 `rows` 的初始化表达式取得元素类型。某个读取点的临时收窄不会改写声明。
对于没有注解和初始值的 `let item`，变量注解、类型别名或形参注解中的 `typeof item`
可以使用到达查询点的赋值。回调形参还需满足[闭包捕获](analysis.md#闭包捕获)的稳定性要求。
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

#### 成员选择与调用证据

继承、类字段、多候选、方法返回值、数组迭代和回调推导的证据最多为 `constrained`。
`typed_member` 表示这条推导路径。缺失类型、未支持的泛型替换与联合类型分支收窄不会触发同名属性搜索。

JS / TS / TSX 从 SDK 的属性访问节点取得具名成员及其直接接收者的源码范围。
TS / TSX 的 `await load<T>(x)` 中，调用范围从 `load` 开始，`await` 作用于调用结果。
调用绑定、实参提取与返回值推导共用这一边界。`(await load)<T>(x)` 则先等待被调用的值，保留括号范围。

JS / TS / TSX 的方法调用与属性读取共用接收者范围。项目 checker 可以直接返回[仓内声明位置](compiler.md#编译器提供的接收者类型)，
包括泛型接口的属性、继承的方法和对象字面量的键。SDK 解码类型中的字符串转义，声明仍使用原文的字节区间。
类型检查给出静态目标，别名写入和回调替换后的实际调用目标仍可能不完整。
如果接收者类型已知，缺少目标方法时停止。`this`、局部实例初始化及显式导入的类也可提供方法候选。
只有缺少类型证据的简单接收者标识符才尝试同文件的同名类实例方法，置信度为 `speculative`。
接口签名和其他对象字面量中的同名方法不参与这种推测。链式访问不会仅凭末尾方法名确定目标。
构造调用指向 Class。

函数值声明拥有自身函数体中的调用。作为实参直接传入的内联回调，其函数体中的静态调用依赖归属到
外围声明，例如 `items.map(x => format(x))` 保留对 `format` 的依赖。该关系不保证回调在运行时执行。
对象字面量中，标识符键直接接收箭头函数、函数表达式或生成器函数时，该 `Property` 形成 callable 边界。
例如 `function make() { return { run: () => work() } }` 中，`make.run` 持有指向 `work` 的 `calls`。
属性名不引入词法变量。TS 和 TSX 的[属性调用](analysis.md#属性中的函数值)分别检查声明和函数体。
无显式构造器实现的类可以用 `readonly` 实例字段的直接箭头函数或函数表达式初始化器提供调用目标。
可变字段、静态字段、getter 和单独的接口属性签名都不提供这条证明。
若同步函数只把一个形参写入另一个形参的静态属性，且该次调用是读取前唯一可达的写入，可沿[同一次调用的实参](analysis.md#属性中的函数值)恢复目标。

其余函数表达式独立形成 `Function`。例如 `function make() { return () => work() }` 中，
`work()` 的调用者是 `make.=>`。构造闭包时不会自动产生从 `make` 到 `work` 的调用边。
匿名函数以 `=>` 或 `function` 关键字定位，同一作用域中同名的函数由各自的源码位置区分。
具名函数表达式以内部名字定位，该名字只在函数体内可见。计算键与字符串键下的函数也能独立承载依赖，
但无法仅凭键确定外部调用的目标。

### 方法契约

TS / TSX 分别记录显式类型关系和方法契约。具名基类与显式接口的 `extends` / `implements`
在唯一语法绑定时为 `exact`，有多个候选时为 `constrained`。方法不匹配时仍保留这些类型关系。

对类直接声明的方法，[层次查找](../internal/language/adapters/ecmascript/method_contracts.go)
沿 `extends` 选择最近的同名基类方法，沿显式 `implements` 查找接口或其父接口的同名方法。
[项目 checker](../internal/language/adapters/ecmascript/tsprogram/contracts.go) 对每条子句上的实际类型查询成员，
按 TypeScript 可赋值规则比较实现和实例化后的签名，包括方法类型参数和推断返回值。
例如 `Mid<T> extends Base<T[]>`，`Impl implements Mid<number>` 时，
`Impl.take` 要满足 `Base<number[]>.take`，目标仍指向声明 `Base.take`。

两次查找必须指向同一份仓内声明。构造器、访问器、私有方法、重载歧义、静态与实例方法错配、
可见性收窄均不能证明契约。签名中出现 `any` 时保留缺口，避免接受缺失材料导致的 SDK 恢复结果。
检查覆盖替换后的类型实参、仓内对象成员和回调签名，递归形状按符号展开一次，库声明内部不展开。
例如 `Sink<Missing>` 中依赖类型参数的方法可以在[补料后解析](../tests/semantics/type_relations_test.go)，
同一个接口的 `ok(): number` 可独立确认。

通过校验的基类方法产生 `overrides`（`base_method`），接口方法产生 `implements`（`interface_method`）。
关系位置是实现方法名，证据位置是目标方法名，置信度受父类型绑定路径限制，最高为 `constrained`。
独立编译器参照与未评估范围见 [TypeScript 仓库评测](corpus/typescript.md)。

### 调用参数与资源引用

JS / TS / TSX 遍历 SDK 调用节点，提取函数调用与构造表达式的浅层参数、
源码范围、ESM 绑定或未遮蔽全局身份，保存在 `Facts.Invocations`。具名别名、namespace/default
导入及局部遮蔽参与绑定；未知目标保留语法事实，不能仅凭名称套用库语义。
参数保留原文、无转义字符串值、spread 标记和当前模块 URL 语法，不递归执行或求值。

语言适配器不识别文件读取 API，也不自动把字符串视为文件路径。
启用 `Options.ResourceReferences` 后，所属声明或文件通过 `uses_resource` 连接目标 Document。
发布 `ResourceUse` 时可沿 `binds_to` 查看同一目标。规则与补料行为见[资源引用](resources.md)。

## Manifest 格式

`Capabilities("gomod", "toml", "json")` 描述清单提取边界；普通 JSON/TOML 文件不自动成为清单。
go.mod 提取模块名并贡献 Module；pyproject.toml 和 package.json 提取显式项目元数据，
不创建同名导入命名空间。适配器使用专用清单解析器，名称和版本保留来源位置。
支持范围、缺口与查询见 [Manifest 材料](document.md#manifest-材料)。

## 未支持的语言

Java、Rust、C/C++、Ruby 等文件保留文档身份。请求语义分析时报告 `unsupported_language`。
它们不会阻断同一快照中[其他输入的分析](../multilanguage_test.go)。

## 声明到图的覆盖契约

枚举值说明图能表达什么；语言能力声明说明适配器承诺什么；BuildReport 说明本次输入遇到了什么缺口。
测试 [static_structure_test.go](../tests/semantics/static_structure_test.go) 同时检查类别、名称位置、签名与关系，
避免只验证存在同名节点。

| 输入结构 | 图中表达 | 覆盖边界 |
|---|---|---|
| Go `var A, B int` / 多名 const | 每个名称独立 Variable / Constant、declares、encloses；签名可共享同一源码范围 | 变量不成为其他同组变量的词法父级 |
| Go 函数、方法、类型、字段 | 具体节点、名称范围、声明头签名 | 保留显式语法；不代替 go/types |
| Python 函数、类、方法 | Function / Class / Method、词法结构、声明头签名 | 动态绑定仍按语言限制报告 |
| JS/TS 类字段、TS 接口属性与方法 | Field / Property / Method，词法和成员关系 | 未支持的计算名称、解构和签名形态记录 unsupported_declaration |
| TS/TSX 具名 namespace | Namespace、encloses、contains；内部绑定与显式导出访问 | 合并声明记录 unsupported_namespace_merge；点分声明、ambient module 保留缺口并隔离其子声明 |

普通函数的 `calls` 与对应 `CallSite` 的导航绑定共享词法依据。多个已保留绑定可提供 `constrained` 候选。
未知绑定遮蔽同名函数。未支持的容器不把子声明提升为文件顶层声明。
词法父级必须在同一文件严格包含子声明范围，因此每个已保留声明有唯一、无环的 encloses 路径。

已知缺口检测不等于全语言完备性：尚未建模的语法仍需由能力说明、语料对照和新增契约测试发现。

## 语言接入

[Adapter](../internal/language/adapters/adapter.go) 负责选择编译器、组织输入、投影单文件与项目事实，并声明能力边界。
在 [pass.Plan](../internal/pass/pass.go) 中安排本编译单元的 SDK 查询、绑定和 IR 写入。共用编译器的方言可以通过 `CompileAs` 合并路径，保留原始语言标记。
具体语言规则集中在 [language/adapters](../internal/language/adapters)。
共用的语法提取在 [frontend/syntax](../internal/frontend/syntax)，模块绑定在 [language/module](../internal/language/module)。
[注册项](../internal/language/registry.go)声明实际能力、限制和[参与的 Pass](pass.md#语言如何选择-pass)，
不保存跨快照可变状态。适配器在[提取](frontend.md)时借用语法树，分析时将结果写入本轮 [IR](ir.md)。

语言识别、清单文件名和扩展名由 CodeGraph 注册表统一选择。

### 复用编译器库

优先让语言 SDK 完成其支持的编译工作。根据调用方提供的材料选择单文件或项目级查询，再把结果转换为通用 IR。
库的实现语言和它分析的源码语言彼此独立。语言专有的前端由适配器调用，通用算法可以在共享分析阶段复用。

以 Python 的作用域分析为例，编译器符号表可以区分局部名称、全局名称和闭包自由变量。
适配器还需要把这些分类关联到源码中的声明与使用位置。后续 Pass 才能读取具体的写入、到达定义和导入来源。
同一名称在函数内属于局部变量，仍不足以确定某次读取能到达哪一次赋值。

选择实现时，先核对库接受的输入和返回的事实。能直接复用当前语法树时，优先共享同一轮解析。
库需要独立 AST 时，对照固定语料验证位置映射、缺失依赖时能保留的事实，以及解析时间和内存开销。
适配器将结果转换为脱离库对象的事实，保留证据和未知项。跨文档查询只使用调用方提供的快照。
同一类事实由一个实现负责，避免两个解析器对同一位置给出互相冲突的绑定。
