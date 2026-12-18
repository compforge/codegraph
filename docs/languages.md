# 语言能力与限制

本篇说明语言适配器能从已提供源码中建立哪些证据，以及哪些行为仍缺少静态依据。
组织身份见 [命名空间组织](namespaces.md)，接入新语言见[适配器契约](#语言接入)和[语言 Pass 登记](pass.md#语言如何选择-pass)。

## 查询能力

| API | 表达的信息 |
|---|---|
| Language(path) | 路径对应的注册 grammar |
| Languages() | 已注册的 grammar 名称，不加载全部 parser |
| Capabilities() | 内置语言适配器的组织、声明、使用位置、关系、文档、marker 与限制 |
| Capabilities("rust", "java") | 按需查询其他注册语言的 outline 能力；未知名称不返回能力 |

grammar 可用不表示语义完整。具体类别与语言覆盖以实际注册项、契约测试及本次 BuildReport 为准。
没有 grammar 的材料处理见 [Document 契约](document.md)。

## 文件结构

Graph 通过 encloses 和声明位置保留词法嵌套，通过 contains 保留语义成员归属。
消费侧从节点和关系生成文件 outline，见 [从 Graph 读取文件结构](query.md#从-graph-读取文件结构)。

Go、Python 和 JS/TS 消费 Canopy `pkg/facts` 的声明、签名与调用参数事实，并投影名称和成员归属。
通用适配器复用注册的声明 query 与 Outline；上游尚未覆盖的范围保留有界补充。
结构视图覆盖图已接纳的声明，query 遗漏及未支持的结构由 BuildReport 说明。

## 声明文档

`Capability.Documentation` 表示适配器支持普通声明文档提取；`Limitations` 同时声明语言规则。
文档复用已有解析过程，绑定到具体声明发生位置，不按裸名称关联，也不从普通文档推导 marker。

| 语言 | 提取范围与归属规则 |
|---|---|
| Go | AST 关联的声明、字段和接口方法前置文档注释；单项声明可继承组注释，多项组注释不分配给某个成员；不提取行尾注释 |
| Python | 类和函数体的首条普通字符串表达式，包括嵌套、decorator、async、括号和相邻字符串；排除 bytes、f-string、后续字符串与模块 docstring |
| JS / TS / TSX | 已提取声明紧邻的独立 JSDoc 块，支持 export、ambient 和单项变量声明包装；排除空行分隔、行尾及多项变量语句的共享注释 |
| 其他 grammar | 尚未提供普通文档提取，Documentation 为 false |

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
不将语法错误恢复结果当作可靠提取：例如当前 grammar 不接受的 TypeScript `export type *`
仍按解析缺口处理。Annotation 支持受语言适配器限制，Java 等只有声明能力的语言尚未提供修饰关系。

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

同目录同 package 名的源码贡献 Package；提供 go.mod 或 ModulePath / GoModules 时，Module
通过 contains 组织所辖 Package。最具体模块根决定归属，目录嵌套不推导父子包或父子模块。

### 声明与组织

提取函数、方法、命名 struct/interface、字段、接口显式方法、其他命名类型、类型别名、
变量和常量（含同组多名称声明），以及声明文档注释 marker。
var/const 的空白标识符不声明节点；其类型和初始化表达式仍贡献引用及调用。Type 表达其他命名类型，TypeAlias 表达显式别名，
不会因右侧语法而丢失别名身份。

命名 struct/interface 和有归属的匿名嵌套成员保留上游提供的层级；提升成员不展开。
同组字段各有身份并互为兄弟，内嵌结构体字段按非限定类型名命名。
Go 函数字面量以 `func` 关键字定位，作为独立的 Function 拥有闭包体内的调用。回调参数的实际调用目标仍需绑定证据。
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
同文件可证明的词法引用为 exact，同包跨文件和 import 名称匹配的引用为 constrained。
同组多名称 var/const 的引用按各自声明绑定，局部同名声明遵循词法遮蔽。

当 `T(x)` 或 `pkg.T(x)` 中的 `T` 唯一绑定到类型声明或类型别名时，按类型转换处理。
保留 `uses_type` 和对应的 `TypeUse`，不发布 `CallSite`，也不产生调用诊断。
判断只使用被调用名称的绑定。参数中的调用、遮蔽类型名的局部函数值仍独立解析。
补入其他文件后，按本轮绑定重新判断。

`F[T](x)` 和 `pkg.F[A, B](x)` 沿用同一分类规则。Canopy 在赋值、返回等位置可能省略被语法树归为
类型转换的单参数应用。适配器用已有的 Go AST 按完整范围补齐缺失位置，避免重复记录嵌套调用。
单个方括号也可能表示索引。局部绑定能证明 `handlers[i]` 是元素访问时，不把 `handlers` 当作被调用的函数。
跨文件名称在单文件提取时可能仍有歧义。

复合字面量的字段键按已加载类型及别名提出 constrained / composite_field；map、数组键保留词法引用。
当外层数组、切片或 map 明确给出元素或键的类型时，嵌套字面量可以省略类型，例如 `[]Item{{Key: 1}}`。
无法从容器恢复具名类型时，字段键保留缺口。

成员引用与调用共用接收者类型传播：

- 显式类型、局部初始化和变量别名提供字段、方法与接口嵌入方法的候选。
- 对同包另一文件中的 `defaults.Label`，按包作用域查找变量 `defaults`，在声明文件中解释显式类型、
  复合字面量或取址字面量。局部同名变量仍按其词法绑定解析，普通源码不使用测试文件中的声明。
- 对标准库 `slices.Clone`，结果保留切片类型，索引后的元素仍能提供字段读写与方法选择的依据。
  显式类型实参优先。按导入路径和别名识别，局部遮蔽和其他包的同名函数不适用。
- 成员链沿字段声明类型传播。匿名结构体的直接字段可以提供下一次选择所需的类型，字段类型使用定义文件的导入环境。
- 索引和 range 从容器元素或键获得线索，函数体内的 `...T` 参数按 `[]T` 处理。类型断言保留断言类型。
- 在 `load := Make` 后调用 `load().Save()`，可沿包内其他文件或导入包的函数签名确定结果类型。
  多次赋值产生的函数候选保留为 constrained，不按源码顺序认定最后一次赋值生效。
- 函数、方法及有签名回调沿已加载返回类型传播，多返回值按槽位对应，空白变量不改变槽位。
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

已解析静态函数调用中，传给具名接口形参的 `T{}` / `&T{}` 提供接口调用实现候选，
支持跨包构造函数注入。保留原接口方法目标，新增 calls 使用 speculative / interface_argument；
按接口声明身份连接，不把其他同名实现加入候选，测试文件注入不扩散到生产文件调用。
这不是对象级数据流证明：不同实例共享同一接口候选集合，不验证方法签名或值/指针方法集。
首轮仅处理直接命名形参、具名具体类型字面量及接口直接导出方法；变量实参、类型别名、
泛型替换、变参接口、嵌入接口方法及方法/回调的参数传递不扩展实现候选。

interface 嵌入形成 extends，struct 嵌入表达组合。
同包具名类型按接口的全部直接方法匹配。比较参数和结果的顺序、数量、类型身份及变参标记，
忽略参数与结果名。支持预声明类型（含 byte / uint8 等别名）和同包唯一绑定的具名类型。
任一必需方法缺失或签名明确冲突时，整个接口都不建立实现关系。类型身份未确定时，
例如涉及未解析的导入或复合类型，仅保留 speculative / method_name_set 类型候选。

全部匹配时，类型和对应方法各自发布 constrained 的 implements。类型边的 value_method_set 表示
值方法集已满足契约，pointer_method_set 表示至少一个必需方法使用指针接收者，只有指针方法集满足契约。
两者都以具名类型为端点。方法边使用 method_signature。空接口、嵌入接口和类型项接口不参与推断，implements 推断只检查直接声明的方法。

不评估 build tags、第三方模块或编译器类型检查；//go:embed 记录 unsupported_resource，不读取嵌入资源。
能力测量与独立参照见 [Go 仓库评测](corpus.md)。

## Python

### 模块与导入

提取函数、类、模块/类赋值声明、源码导入、显式模块绑定、局部函数调用和前置注释 marker。
import 指向 Module / Package，from-import 与 alias 可连接已加载声明。
函数内的同名 import 遮蔽外层导入，其他函数仍使用各自可见的[导入项](analysis.md#从导入项到使用位置)。显式导入的类可以参与构造与方法绑定。
同名导入与简单赋值按[到达定义](analysis.md#到达定义)解析。分支内读取本路径的写入，汇合处合并仍可达的候选，
模块转导出读取正常出口的绑定。直接复制函数值时，目标取决于赋值当时的来源。删除或未赋值的路径会阻止确定的导入绑定。
`for` 和 `while` 的回边参与[数据流求解](analysis.md#数据流求解)，`break` 跳过循环的 `else`，`continue` 回到下一次迭代。
异常处理等未建模区域的写入按未知处理，其他名称保留原有定义。延迟执行的函数体不根据定义位置推断外层写入的先后顺序。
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

Lambda 默认值调用属于创建函数时的表达式，函数体调用仍保留延迟执行缺口。
函数体内的 `global` 将读写重定向到模块，`nonlocal` 指向最近的外层函数绑定。
先收集作用域内的绑定，再处理指令，允许外层赋值位于内层函数定义之后。
捕获仍指向同一份外层存储。动态重绑定和执行顺序不在这个模型中。
实例首参数、显式类型及局部实例初始化可定位类方法；类构造调用指向 Class。
函数形参的具名类型在签名位置绑定，可引用本地类、导入别名或模块别名下的类；缺少该类的源码时保留调用诊断。
接收者未知时仅在同模块按方法名提出候选，运行时 MRO 不在查找模型内。

具名基类复用模块绑定，唯一可证明目标为 exact，绝对导入或多个来源仍为 constrained；
动态基类表达式和缺少目标产生局部诊断。

### 单文件语句事实

Facts.Statements 保留语句顺序、作用域和受限表达式词汇，供控制流分析和搜索路径解析使用。
参数目标只保留绑定名，默认值独立保留在函数 prelude；注释和普通字符串内部文本不消耗上下文展开预算，
字符串插值仍保留可执行表达式。达到语句、表达式或深度预算时保留 `context_limit` 诊断。
import 事实保存绑定名及语句挂靠。结构是语言中立的，当前只有 Python 捕获，未实现的语言为空。
图消费侧读取绑定后的节点与关系。测量边界见 [Python 仓库评测](corpus/python.md)。

## JavaScript / TypeScript / TSX

### 模块绑定

提取声明、源码 import、局部函数调用及前置注释 marker，包含 export 包装和 enum 成员。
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

提供严格 JSON 格式的 tsconfig.json 并明确 rootDir 和 outDir 时，可以把缺失的输出路径映射回源码。
例如 `tests/a.mjs` 导入 `../dist/index.js`，在 rootDir 为 src、outDir 为 dist 的项目中可绑定
`src/index.ts`。支持 files、目录及常见的单段递归 include/exclude 模式。已有文件优先，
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
同名参数会遮蔽类 `extends` 所读的值，`implements` 和接口 `extends` 仍可使用外层类型。
仅通过 `import type` 引入的类无法提供运行时基类。
类型谓词 `item is Item` 的左侧读取形参，右侧查找类型。
对象字面量的普通键定义属性，简写和计算属性中的值表达式贡献引用。解构的属性名独立于局部绑定。
对变量声明中的解构，Canopy 提供各绑定名的范围。CodeGraph 用这些名字处理遮蔽和类型传播，
初始化表达式产生的依赖归属外围声明。共享同一初始化表达式的绑定名不单独发布为 Variable 节点。
在 `const {label} = item` 和 `const {label: text} = item` 中，`label` 都是对 `item` 的属性读取，
前者同时声明局部变量 `label`，后者声明 `text`。

TS / TSX 的成员读写从接收者向前追溯参数、变量、属性与具名函数返回值的显式类型。
`this.job.run()` 可以沿当前类的实例字段、私有字段或构造器参数属性定位 `run`。
箭头函数保留外围 `this`。普通嵌套函数和对象方法有自己的接收者。静态成员使用类值。
普通构造器参数只提供局部绑定，带可见性或 `readonly` 等修饰符的参数同时声明类字段。

三元表达式和 `??` 两侧都有类型证据时，可以用共同类型或联合类型继续查找成员。若一侧为 `null` 或未遮蔽的 `undefined`，
另一侧可以提供类型。未知分支不会被当成空值。未遮蔽的 `InstanceType<typeof C>` 需要唯一的类值，
其中 `C` 可以来自已解析的动态导入解构。异步函数直接返回对象字面量时，回调参数可使用返回类型中
一层 `Promise` 内的接口契约。[跨文件用例](../tests/semantics/projected_receivers_test.go)同时检查 O1 与 O2。

类型名在注解所在的作用域绑定，可沿导入及转导出定位。同一作用域内的同名接口声明可以共同提供成员。
返回的匿名箭头函数也可以从参数注解推导接收者类型，例如 `(ctx: Context) => ctx.item.save()`。
没有显式注解的简单参数可从默认值表达式推导类型，例如 `function run(item = load())`。
显式注解即使无法解析也优先于默认值。默认值提供静态类型线索，不能证明调用者省略了实参。
[跨文件示例](../tests/semantics/receiver_values_test.go)同时验证参数遮蔽和 Go 容器元素的读写位置。

支持 `const` 别名，也可沿函数、实例方法、静态方法和 getter 的显式返回类型继续查找成员。类型别名按定义位置展开，循环引用没有类型依据时停止。

对于 TS / TSX，具名函数、绑定到变量的箭头函数和函数表达式、方法与 getter
可以通过 [函数摘要](analysis.md#函数摘要) 推导未声明的返回类型。
推导要求所有可达的非空返回值都有类型证据，支持多个返回分支及 async 返回。
显式注解优先，生成器及含未建模控制转移的函数体跳过摘要推导。推导的返回值证据最高为 `constrained`。

TS / TSX 对无显式注解的 `const` 函数别名沿初始化位置追踪，支持连续别名、值导入和转导出。
例如 `const load = fetchItem` 后的 `load()` 读取局部变量，同时以 `callable_binding` 为依据调用原函数，
精度最高为 `constrained`。对于 `let f = a; if (flag) f = b; f()`，最后的调用合并两次赋值到达的函数候选。
未赋值的路径、未知写入、缺少来源的参数、纯类型导入和循环别名无法提供完整的函数目标证据。
[函数值绑定](analysis.md#函数值绑定)说明返回类型与调用关系怎样共享目标。

TS / TSX 的 [控制流分析](analysis.md#控制流与类型收窄)覆盖 `if`、三元表达式、`&&` 和 `||` 的短路路径，以及 `return` 和 `throw`。
局部变量或参数通过 `instanceof` 检查后，可在匹配路径读取实例字段或调用方法。重新赋值会使旧类型证据失效。
在 `if (x instanceof Holder) { const h = x; h.job.Run() }` 中，`h` 继承该读取位置的类型。
若 `Holder.job` 的声明类型为 `Job`，[联合推导](analysis.md#固定点求解)可沿字段或有返回注解的方法找到跨文件的 `Job.Run`。
同名的块级变量独立追踪。`while`、`do … while`、`for`、`for … in` 和 `for … of` 支持循环回边与无标签的 `break`、`continue`。
带标签的语句、异常处理和延迟执行的函数体不继承路径证据。普通 JavaScript 跳过控制流和类型推导相关的 Pass。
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
类和接口的实例字段、属性、getter 及方法返回值共用这条规则。直接继承的成员可以从
`extends Box<Row>` 取得实参。数组、Promise 等外层结构按顺序保留，推导结果最高为 `constrained`。
显式调用 `create<Row>(value)`、泛型方法和别名链使用同一套[形参替换](analysis.md#泛型实例化)。
方法自身的类型参数优先绑定自己的显式实参。参数仍未确定时，仅停止依赖该参数的推导。
TypeScript 和 TSX 的 `T extends Entity` 为成员访问提供[类型参数上界](analysis.md#泛型上界与成员查找)。
可调用声明优先复用 Canopy 签名，类、接口等声明从类型参数的 `constraint` 提取同一种事实。
`T = Entity` 只声明默认值。无上界的类型参数自身不提供成员，`T & Entity` 仍可使用 `Entity` 的成员。

省略类型实参时，TypeScript 和 TSX 支持从位置确定的值实参做[泛型实参推导](analysis.md#泛型实参推导)。
支持直接形参 `T`、数组、Promise、可迭代层、元组槽位和身份一致的泛型应用，如 `Box<T[]>` 和 `Map<K, T>`。
从第一个展开实参开始停止位置匹配。当前不补默认类型，不按结构相似性匹配泛型，也不从回调函数体猜测类型参数。

枚举在值位置暴露具名常量。例如 `State.Ready` 可以通过导入别名、模块命名空间或
`const` 别名定位到 `Ready` 的声明。只记录读取，不推断反向数字索引、计算键、写入或调用。
仅有类型导入、枚举实例或被遮蔽的值名都不能证明这条依赖。

泛型别名也可以提供与类型参数无关的成员。例如 `type View<T> = Job<T>` 保留 `Job.run` 的签名。
若 `run(ctx: Context, value: T)` 采用对象字面量实现，可以从接口推导 `ctx` 的类型及后续成员依赖，
精度最高为 `constrained`。`View<Row>` 还可以将 `Row` 传递给 `value`，`View<T>` 中未确定的 `T` 则继续保留。

Canopy 提供类型别名、泛型实参、联合类型分支及字符串字面量。CodeGraph 在类型书写处绑定名称。

未被遮蔽的 `Pick` 和 `Omit` 可以按成员名限制查找。例如 `type Public<T> = Omit<Job<T>, "reset">`
保留 `Job.run` 的契约，排除 `reset`。跨文件别名链上的每一层限制都要满足，置信度最高为 `constrained`。
键必须是无转义的字符串字面量或完全由这类字面量组成的联合类型。遇到 `"run" | K`、`keyof T`、
不完整语法或其他未知键时停止这条推导。局部同名声明仍按普通类型绑定。

#### 类型表达式

TypeScript 和 TSX 将索引访问和未被遮蔽的工具类型映射为[共享类型运算](analysis.md#类型求值)。
局部声明、导入和同名类型参数优先。嵌套运算保留书写顺序，推导结果的置信度最高为 `constrained`。

| 源码 | 支持范围 |
|---|---|
| `T["field"]` | 按无转义字符串字面量选择成员。方法保留签名，属性和 getter 提供成员类型。 |
| `T[0]`、`T[number]` | 按非负十进制整数选择元组槽位或数组元素。`number` 选择数组元素或合并元组的全部槽位。 |
| `Parameters<F>` | 从具名函数、方法或函数类型取得有序参数元组。未知参数保留位置。 |
| `ReturnType<F>` | 获取签名结果或已有返回值分析能证明的函数结果。 |
| `Awaited<T>` | 解开连续的 Promise 和 PromiseLike 层，对联合类型分别求值。数组内部的 Promise 层保留。 |
| `NonNullable<T>` | 延续成员查找对 `null` 和 `undefined` 的处理。此结果不能证明运行时值一定存在。 |

暂不求解任意计算键、映射类型、重载选择或自定义 thenable 协议。
仅凭迭代能力无法推导 `T[number]`。查询类型时不加载标准库或第三方声明。

#### 联合与交叉类型

TypeScript 和 TSX 的成员选择先解析完整的接收者类型，再按操作检查各分支。

| 接收者 | 成员规则 |
|---|---|
| `A & B` | 收集提供该操作的组成类型的声明。例如 `Client & { close(): void }` 可同时访问 `Client` 的成员和 `close`。 |
| `A \| B` | 所有分支都必须支持本次操作。两个分支都声明 `id` 时，读取 `x.id` 保留两个声明作为候选。只有一方声明的成员需进一步收窄才能使用。 |

联合类型中的 `null` 和 `undefined` 沿用可空访问规则。例如 `current()` 返回
`Catalog | undefined` 时，`current()?.find()` 可以依赖 `Catalog.find`。
其他分支必须全部解析，`A | Missing | null` 不能仅凭 `A` 确定目标。
同名成员按读取、写入和方法调用分别选择。函数值字段可以支持读取，单凭字段声明无法证明方法分派。

例如 `Box<T>` 有成员 `item: T`，`x` 的类型为 `Box<A> | Box<B>`。
`x.item` 只依赖一份 `Box.item` 声明，下一次查找仍使用 `A | B`。
若组成类型都有数组或 Promise 外层，先按顺序取元素或等待结果，再在对应的组成类型上查找。
成员返回类型缺乏证据时，保留已确定的成员依赖，在下一跳停止。

#### 联合类型的条件收窄

判别联合类型可以沿控制流收窄。例如 `Item = A | B`，其中 `A.kind` 为 `"a"`，
`B.kind` 为 `"b" | "c"`。比较 `x.kind === "a"` 时仍读取两份声明。
若不相等就返回，后续的 `x.onlyA` 只依赖 `A.onlyA`。排除 `"b"` 时仍须保留可能取 `"c"` 的 `B`。

支持局部变量或参数上的静态成员路径、`===` 和 `!==`，可比较普通字符串、布尔值和十进制非负安全整数。
只有必选成员的完整字面量集合能排除分支，可沿唯一绑定的类型别名跨文件查找。可选字段、开放类型、宽松相等及 `switch` 不提供这份证明。

`if (r.ok)` 产生 `Truthiness` 条件。对必选的布尔字面量标签，真路径排除 `false`，假路径排除 `true`。
宽泛的 `boolean`、可选成员及非布尔值保留可能性。取反、短路、提前退出都沿用共享的路径条件。

`"value" in r` 产生 `PropertyPresence` 条件。当至少一个已知分支声明了该属性时，
对成员列表完整的接口和对象类型，真路径排除未声明该属性的分支，
假路径排除必选该属性的分支。可选属性在两边都可能出现。索引签名、继承、接口合并或无法完整提取的属性列表保留不确定性。
在 `Meta & (Success | Failure)` 中，若只有 `Success` 提供该属性，真路径保留 `Meta & Success`。
多个交叉项都可能提供该属性时，无法唯一确定来源。测试只接受静态字符串键，动态键不参与筛选。

复合类型产生的成员证据最高为 `constrained`。分析不检查完整的赋值兼容性。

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
支持嵌套对象、普通标识符键、无转义的字符串键和已有方法声明。
表达式可以通过返回值、解构、数组回调和泛型实例化继续传播。显式类型注解优先。

展开按源码顺序覆盖。可以沿对象字面量、成员集合完整的接口和内联对象类型查找。
计算键、未知展开或同名可选属性可能遮蔽此前的写入，但不会影响后续的直接写入。
不跟踪对象构造后的修改、原型链和动态键值。

#### 其他接收者类型

显式构造实参随实例传递，`new Repo<Row>()` 的成员可以在 `Row` 的绑定下继续实例化。
对于 `const store = new Store()` 和类中的 `readonly store = new Store()`，在初始化位置解析构造器。
只有唯一定位到 Class 时，才沿实例类型继续查找成员，置信度最高为 `constrained`。
例如其他文件里的 `session.store.list()` 可以据此关联到 `Store.list`。
显式类型注解优先，即使注解暂时无法解析，也不使用初始化表达式覆盖它。
可变字段和静态字段不通过初始化值推导实例成员。

参数、属性和返回值中的内联对象类型以定义文件和语法范围区分，只有直接成员参与查找。
按外层到内层记录数组（包括 `readonly`、`Array`、`ReadonlyArray`）和 `Promise`、`PromiseLike`。
例如 `Promise<Item[]>` 先 `await` 再取下标，`Promise<Item>[]` 则先取下标再 `await`。
同名声明或泛型形参遮蔽内建容器名时，停止这条推导。

#### 索引签名

TS 与 TSX 支持内联对象和无继承、未合并接口中的 `[key: string]: T` 或 `[key: number]: T`。
未被遮蔽的 `Record<string, T>`、`Record<number, T>` 与完整的字符串字面量键集合也会生成[索引签名](analysis.md#索引签名)。
`Readonly` 可以保留内部类型。`Record<"a" | "b", Row>` 可通过 `.a`、`["b"]` 或枚举取得 `Row`，任意 `string` 下标无法证明键属于该集合。
当前要求键域匹配，不执行数字与字符串之间的隐式转换，也不展开任意映射类型。

#### 标准库类型模型

[模型](../internal/language/adapters/ecmascript/collections.go)提供本次分析所需的签名，无需加载标准库或第三方声明。
对有唯一索引值类型 `T` 或元素类型 `T` 的数组，未被遮蔽的 `Object.values`、`Object.entries` 和 `Object.keys`
分别给出 `T[]`、`[string, T][]` 和 `string[]`。枚举结果不能证明某个特定键一定存在。

[数组字面量](analysis.md#数组元素类型)按元素类型合并，支持嵌套数组和展开已知可迭代对象。
`rows ?? []` 及 `flag ? rows : []` 都能保留已知数组的元素类型。未知元素、稀疏数组或缺少迭代证据的展开值会停止推导。
`rows[i]` 要求 `rows` 有数组类型，且 `i` 有 `number` 类型证据，例如数字字面量、显式注解、函数返回值或回调索引。
字符串键、`bigint` 和未知下标不提供这份证据。当前不跟踪数组后续写入对元素类型的影响。

同步 `for (const x of xs)` 和数组展开共享[迭代规则](analysis.md#迭代与位置投影)。
支持数组、定长元组、`Iterable<T>`、`IterableIterator<T>`、`ArrayIterator<T>` 和 `MapIterator<T>`。
`for…in`、`for await…of` 和自定义迭代协议不使用这条规则。
参数、`const`、循环及回调中的解构可沿静态属性名、迭代元素或元组位置逐层追踪。
元组支持标签、`readonly` 和非负十进制整数下标。动态下标、变长元组、默认值、计算键和剩余绑定保持未知。

| 已证明的接收者 | 直接迭代 | `keys()` 迭代 | `values()` 迭代 | `entries()` 迭代 |
|---|---|---|---|---|
| `T[]` 或只读数组 | `T` | `number` | `T` | `[number, T]` |
| `Map<K, V>` 或 `ReadonlyMap<K, V>` | `[K, V]` | `K` | `V` | `[K, V]` |

`new Map<K, V>()` 使用显式类型实参。`get(key)` 以 `V` 查找可能的成员，无法证明键存在。
同名词法声明优先。内建签名不会创建标准库 Symbol。

已知数组的 `map`、`filter`、`forEach` 等回调的前两个参数分别为元素与数字索引。
`sort` 的两个比较参数均为元素，`reduce` 和 `reduceRight` 的第二、三个参数分别为元素与数字索引。
`filter` 保留数组类型，`find` 和 `at` 取元素类型。
`map` 和 `flatMap` 通过[回调返回类型](analysis.md#回调返回类型)推导输出数组。
支持直接传入的非泛型箭头函数、函数表达式和能唯一绑定的具名函数。`flatMap` 只展开一层数组。
显式 `map<T>` 和 `flatMap<T>` 都将 `T` 作为输出元素类型。回调结果有歧义或缺少证据时保持未知。
仓内自定义的同名方法使用其自身签名。
唯一的直接接口或对象类型属性在所有前提都确定时为 `exact`。

#### 回调的上下文类型

箭头函数、函数表达式和对象字面量中的方法可从变量注解、显式返回类型或仓内函数与方法的实参位置
取得[期望类型](analysis.md#上下文类型)。例如 `visit("key", row => row.save())` 先取 `visit` 的第二个形参，
再取回调签名的第一个形参。显式 `this` 不占实参位置。函数类型别名保留定义环境，
`Store<Row>.visit` 的回调参数若直接引用类的类型参数，则在 `Store<Row>` 的应用处绑定 `Row`。
数组规则只用于已证明的数组。仓内类上同名的 `map` 仍按所选方法的签名推导。

`typeof fn` 和 `typeof ns.fn` 可引用唯一绑定的仓内函数签名，其中 `ns` 是模块命名空间。
查询按值名称查找，支持 `import type` 和类型别名。类型专用导入只提供静态证据。
同名类型、未知值、重载实现和缺失的形参槽位均不能替代所需的函数签名。

对象字面量中的函数属性和简写方法（包括 `async` 方法）只采用接口或对象类型的唯一直接成员签名。
例如 `Task<Row>` 的接口声明为 `run(item: T)` 时，`run: item => item.save()` 可保留对
`Row.save` 的依赖。写成 `async run(item) { item.save() }` 时也能推导出相同的参数类型。
在别名定义处写明的实参可以传递这份契约。例如 `type Job = Task<Row>` 中的 `Row` 始终在别名定义处绑定，
即使使用 `Job` 的文件另有同名声明。接口签名中的具体类型仍在接口声明处绑定。
显式形参注解优先。遇到展开实参时停止后续槽位匹配。重载歧义、方法自身未解出的泛型形参、
复合接收者的多分支签名均不据此推导。

#### 成员选择与调用证据

继承、类字段、多候选、方法返回值、数组迭代和回调推导的证据最多为 `constrained`。
`typed_member` 表示这条推导路径。缺失类型、未支持的泛型替换与联合类型分支收窄不会触发同名属性搜索。

JS / TS / TSX 从 Canopy 的 `MemberRef` 取得具名成员及其直接接收者的源码范围。
TS / TSX 的 `await load<T>(x)` 中，调用范围从 `load` 开始，`await` 作用于调用结果。
调用绑定、实参提取与返回值推导共用这一边界。`(await load)<T>(x)` 则先等待被调用的值，保留括号范围。

TS / TSX 的方法调用与属性读取用同一范围追溯接收者，复用类型推导和继承查找。
如果接收者类型已知，缺少目标方法时停止。`this`、局部实例初始化及显式导入的类也可提供方法候选。
只有缺少类型证据的简单接收者标识符才尝试同文件的同名类实例方法，置信度为 `speculative`。
接口签名和其他对象字面量中的同名方法不参与这种推测。链式访问不会仅凭末尾方法名确定目标。
构造调用指向 Class。

函数值声明拥有自身函数体中的调用。作为实参直接传入的内联回调，其函数体中的静态调用依赖归属到
外围声明，例如 `items.map(x => format(x))` 保留对 `format` 的依赖。该关系不保证回调在运行时执行。
对象字面量中，标识符键直接接收箭头函数、函数表达式或生成器函数时，该 `Property` 形成 callable 边界。
例如 `function make() { return { run: () => work() } }` 中，`make.run` 持有指向 `work` 的 `calls`。
属性名不引入词法变量，函数体的调用依赖也不能证明外部的 `obj.run()` 在运行时选择了这个实现。

其余函数表达式独立形成 `Function`。例如 `function make() { return () => work() }` 中，
`work()` 的调用者是 `make.=>`。构造闭包时不会自动产生从 `make` 到 `work` 的调用边。
匿名函数以 `=>` 或 `function` 关键字定位，同一作用域中同名的函数由各自的源码位置区分。
具名函数表达式以内部名字定位，该名字只在函数体内可见。计算键与字符串键下的函数也能独立承载依赖，
但无法仅凭键确定外部调用的目标。

具名基类和显式接口关系形成 extends / implements；唯一语法绑定为 exact，多个目标保持 constrained。
TS / TSX 从类的直接方法出发，沿 extends 查找最近的同名基类方法（overrides / base_method），
沿显式 implements 查找接口方法及其继承的契约（implements / interface_method）。
只关联唯一候选，比较已声明的参数、可选性、变参和返回类型，允许实现忽略尾部参数。
构造器、以 `#` 开头的私有名称、重载歧义和带方法类型参数的签名不参与匹配。
方法边的精度最高为 constrained，受父类型绑定路径限制。当前未验证 static、可见性修饰符、
泛型替换或完整的结构类型兼容性。显式类型引用的 exact 只说明目标绑定已确定。
独立编译器参照与未评估范围见 [TypeScript 仓库评测](corpus/typescript.md)。

### 调用参数与资源引用

JS / TS / TSX 复用 Canopy 的调用参数事实，提取函数调用与构造表达式的浅层参数、
源码范围、ESM 绑定或未遮蔽全局身份，保存在 `Facts.Invocations`。具名别名、namespace/default
导入及局部遮蔽参与绑定；未知目标保留语法事实，不能仅凭名称套用库语义。
参数保留原文、无转义字符串值、spread 标记和当前模块 URL 语法，不递归执行或求值。

语言适配器不识别文件读取 API，也不自动把字符串视为文件路径。
启用 `Options.ResourceReferences` 后，所属声明或文件通过 `uses_resource` 连接目标 Document。
发布 `ResourceUse` 时可沿 `binds_to` 查看同一目标。规则与补料行为见[资源引用](resources.md)。

## Manifest 格式

`Capabilities("gomod", "toml", "json")` 描述清单提取边界；普通 JSON/TOML 文件不自动成为清单。
go.mod 提取模块名并贡献 Module；pyproject.toml 和 package.json 提取显式项目元数据，
不创建同名导入命名空间。适配器复用 gotreesitter 语法树，名称和版本保留来源位置。
支持范围、缺口与查询见 [Manifest 材料](document.md#manifest-材料)。

## 其他 grammar 与扩展

通过 gotreesitter 的 grammars.Register / RegisterExtension 注册 grammar 后，通用适配器
使用 tags 和所有权规则提取具体声明、源码贡献及声明内成员。
grammar 明确提供 body 边界时，声明节点也保留签名。未知声明类别保留诊断；缺少 outline、未支持的类别及关系解析能力分别报告覆盖缺口。
仅提供 grammar 的语言以 unsupported_resolution 表示引用未覆盖，不使用通用 Symbol 节点兜底。

Java、Rust、C/C++、Ruby 有真实源码声明契约测试；grammar 接入示例见
[TestRegisteredExtension](../api_test.go)。完整组织与绑定规则需要实现内部阶段接口，
见[语言接入](#语言接入)。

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

[pass.Func](../internal/pass/pass.go) 定义语言 Pass 的输入，[Adapter](../internal/language/adapters/adapter.go) 组合提取、组织、阶段规则与能力说明。
具体语言规则集中在 [language/adapters](../internal/language/adapters)。
共用的语法提取在 [frontend/syntax](../internal/frontend/syntax)，模块绑定在 [language/module](../internal/language/module)。
[注册项](../internal/language/registry.go)声明实际能力、限制和[参与的 Pass](pass.md#语言如何选择-pass)，
不保存跨快照可变状态。适配器在[提取](frontend.md)时借用语法树，分析时将结果写入本轮 [IR](ir.md)。

grammar 识别、清单文件名和扩展名别名由 gotreesitter 注册表统一决定。CodeGraph 注册表只选择语义适配器。
仅注册 grammar 的语言继续使用通用 outline，报告关系解析覆盖缺口。

### 复用编译器库

缺少某类事实时，先看已有依赖或用 Go 实现的编译器库能否直接提供。复用的单位可以小到一个 Pass。
库的实现语言和它分析的源码语言彼此独立。语言专有的前端由适配器调用，通用算法可以在共享分析阶段复用。

以 Python 的作用域分析为例，编译器符号表可以区分局部名称、全局名称和闭包自由变量。
适配器还需要把这些分类关联到源码中的声明与使用位置。后续 Pass 才能读取具体的写入、到达定义和导入来源。
同一名称在函数内属于局部变量，仍不足以确定某次读取能到达哪一次赋值。

选择实现时，先核对库接受的输入和返回的事实。能直接复用当前语法树时，优先共享同一轮解析。
库需要独立 AST 时，对照固定语料验证位置映射、缺失依赖时能保留的事实，以及解析时间和内存开销。
适配器将结果转换为脱离库对象的事实，保留证据和未知项。跨文档查询只使用调用方提供的快照。
同一类事实由一个实现负责，避免两个解析器对同一位置给出互相冲突的绑定。
