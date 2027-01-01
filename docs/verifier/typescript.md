# TypeScript 仓库评测

首个语料为 [compforge/doctor](https://github.com/compforge/doctor)。它包含 CLI、Plugin SDK、
Agent SDK 和示例插件，覆盖跨 workspace 导入、类型与值引用、类成员、泛型及异步调用。
固定 commit 和压缩包 SHA-256 见 [project.toml](../../tests/corpus/projects/typescript/doctor/project.toml)，
源码范围见 [profile.json](../../tests/corpus/projects/typescript/doctor/profile.json)。首次测量见
[测量记录](../../tests/corpus/history/typescript/first-run.md)，循环与 catch 声明修复的复测见
[控制语句绑定复测](../../tests/corpus/history/typescript/control-bindings.md)，剩余声明缺口的修复见
[生成器与私有方法声明复测](../../tests/corpus/history/typescript/callable-declarations.md)。

第二个语料 [Pi](../../tests/corpus/projects/typescript/pi/project.toml) 使用一个根配置关联多个源码目录。
[评测范围](../../tests/corpus/projects/typescript/pi/profile.json)包括 agent、ai、schema 和 telemetry 四个包。
它们通过包名和子路径相互引用，发布入口可能指向尚未构建的 `dist`。
[首次测量](../../tests/corpus/history/typescript/pi.md)比较了提供源码路径前后的依赖覆盖。

## 成员目标

内联类型导入修复前后的跨文件命中与多声明候选核对见[属性复测](../../tests/corpus/history/typescript/inline-type-imports.md)。

`report.json` 的 `evaluation.measurements["property_targets/all"]` 单独度量编译器能唯一定位到
源码属性声明的引用。`expected` 来自编译器，`found` 按引用位置去重，`unexpected` 记录指向其他声明的边。
简写解构同时产生局部声明和属性读取，参照从绑定模式的类型查找原属性，分别核对这两个角色。
属性和方法签名的引用绑定按使用位置及目标标识符的文件、UTF-8 字节范围核对。
这样声明末尾的分隔符不会改变绑定身份。属性声明可以作为引用的来源，例如函数返回类型
`{ token: Token; }` 中的 `Token` 由属性 `token` 直接使用。关系评分按最内层声明核对使用方。
声明完整范围仍独立评分。无法确定唯一目标的引用不计入这个分母。错误的 exact 目标仍会使评测失败。

## 输入与独立参照

参照使用官方 TypeScript 5.9.3 Compiler API，版本及 npm 完整性摘要由独立 package-lock 固定，
不调用 CodeGraph 的解析与绑定实现。每份原始 tsconfig 建立一个 Program，使用同一配置的多个源码根共享该 Program。
只将配置包含且位于指定 sourceRoot 下的源码传给 CodeGraph。文件清单保留摘要与排除原因，
`.d.ts` 作为编译器支持材料，不作为图输入。源码 package.json 的 workspace 名称链接到临时快照中，
模块 exports、路径和条件由 TypeScript 自己解析。

纯源码对照组不提供模块候选。主评测通过 `Options.Imports` 补充两类入口，使用同一批提取结果重新构图。

- 从 workspace 的 `package.json` 读取包名和无条件根入口，即 `exports` 字符串或 `exports["."]` 字符串。
- 所有源码根共用一份 tsconfig 时，读取其 `compilerOptions.paths`，允许包名和包子路径。
  只接受单一、无通配符、直接指向已纳入源码的映射。文件必须归属该包。这样的显式入口优先于发布入口。
  多份配置中的局部别名、候选列表、动态导入和条件导出都不据此推测。

例如 Pi 的 `@earendil-works/pi-ai` 由根配置映射到 `packages/ai/src/index.ts`。
这份上下文只来自配置，验证器在创建 checker 前提取路径，不向 CodeGraph 传递参照解析出的符号或调用目标。
[依赖覆盖](corpus.md#依赖覆盖)在主评测和 `source_only/` 对照中分别计分。
`graph.json` 保存主评测图，重评时只使用保留的图。

评测只读取源码和配置，不安装目标仓库的第三方依赖，也不执行其脚本、测试或业务代码。
缺少外部类型信息可能影响推断。语义诊断完整记录在 oracle.json；只有已加载且能唯一定位的源码
声明才进入内部目标评分，不能解析或存在多个声明的绑定保留 unknown 原因，不猜测答案。
原始配置或语法解析失败则直接使评测失败，不生成空参照。

参照以源码路径、标识符 UTF-8 字节范围标识声明。Compiler API 的 UTF-16 位置转换为 UTF-8 后
再比较，避免中文和非 BMP 字符造成位置漂移。源码输入、profile、编译器锁文件与参照实现共同参与
基线身份；工具链记录 Go、Node 和 TypeScript 版本。

## 评分与边界

| 项目 | 口径 |
|---|---|
| 声明总量 | AST 声明清单，包含参数、类型参数、属性签名、解构绑定等契约外声明 |
| 契约声明 | 函数实现、Class、Interface、TypeAlias、Enum、Module、方法实现、构造器实现、简单命名 Variable 和以标识符为键、直接以箭头函数或函数表达式为值的 Property。比较名称、类别与范围 |
| 引用事实 | 标识符使用位置；声明名、导入导出绑定名及标签不作为使用，模块限定符单列 |
| 调用事实 | call / new 表达式位置，与是否能绑定目标分开统计 |
| import 事实 | import / export 声明和内联类型导入中的字符串模块路径及位置，排除运行时动态导入 |
| 引用目标 | 编译器唯一定位到已纳入图声明类别的内部目标 |
| 调用目标 | 可唯一定位的命名函数直接调用或类构造；方法与回调运行时分派保持未评估 |

类表达式独立计入 Class。具名表达式使用内部类名，匿名表达式使用 AST 中的 `class` 关键字。
变量、类和显式构造器分别计分。例如 `const Box = class { constructor() {} }` 产生三个契约声明。

[具名函数签名](../../tests/cases/testdata/typescript/types/signature-owners/)可以独立拥有类型引用。
例如在 `create` 中定义两个 `find` 重载和一个实现，三处都引用另一个文件的 `Item`，则分别计三对依赖。
即使 `create` 或实现也引用了 `Item`，这些边也不能替任一签名得分。
源码中的 `declare function` 同样按声明位置计分。此规则只决定符号对的来源，调用目标仍按独立参照选择唯一实现。

对 `new Box()`，参照分别核对标识符 `Box` 绑定的类和整段表达式调用的声明。
从 TypeScript 解析出的类声明中选取唯一带函数体的构造器，以 `constructor` 标记位置核对目标。
重载签名仅进入声明清单。没有唯一实现时，调用目标保留为类本身。

在 `{ run: () => work() }` 中，参照按 TypeScript 的 `PropertyAssignment` 确定 `run` 的范围和函数体归属。
`work()` 按调用表达式核对目标，`obj.run()` 的运行时分派仍不评分。普通数据属性和计算键不进入这组属性声明契约。

核对 `obj.run()` 中 `run` 的引用时，优先采用属性名处已有的读取边，例如指向接口成员的绑定。
若属性名没有单独的读取边且调用证据是 `callable_binding`，评分器检查图上 `obj` 的读取目标。
只有接收者唯一、其直接包含的同名 `Property` 唯一且与调用目标一致时，才将该调用边同时计为属性名的引用。
复制到其他对象的函数、独立别名、回调实参和函数返回值都不能单凭调用目标认定标识符绑定。
例如 `const close = connect(); close()` 中，`close` 引用局部变量，调用表达式可以指向 `connect` 返回的函数。
评分器保留 `callable_result` 调用边，单独核对标识符处的读取。缺少读取时，调用目标无法补齐该引用。

对没有变量、标识符属性或直接实参承载的函数表达式，参照按 `Function` 计分。
类字段直接初始化的函数归属该字段，即使字段本身不参与完整声明范围的评分。
函数表达式的内部名称、`function` 关键字或箭头的 `=>` 标识声明位置。函数体内的直接调用仍按原口径评分。

总量分母独立于 CodeGraph 输出，不能通过少输出声明来减少期望目标。exact 正确/错误、非 exact
命中/其他目标、最大候选数、未评估及局部诊断/静默缺口沿用[统一评分](corpus.md)。
额外语法事实需要逐项审定，不自动等同于错误绑定。方法签名可解析不代表已经证明实际运行时目标。

Module 身份、declares/contains、内部关系的来源与位置、编译器解析的源码模块 imports 单独评分。
类型关系、符号转导入与 Evidence 推导语义仍未评估。没有错误 exact 只适用于已评分目标，
不能解释为整个仓库已被完备解析。

## 函数值的调用归属

Doctor 固定在 `2c6dd6edaf04`，共 578 个源码文件。用同一版参照器重评 `3a7372e` 的旧图与
1.13.17 的图，保留相同的 workspace 上下文。下表按调用位置和目标计数，同一目标可被多次调用。

| 调用范围 | 修复前 | 修复后 | 剩余缺口 |
|---|---:|---:|---:|
| 同文件 | 2160 / 2295 | 2295 / 2295 | 0 |
| 同 workspace 跨文件 | 2455 / 2919 | 2918 / 2919 | 1 |
| 跨 workspace | 64 / 74 | 74 / 74 | 0 |
| 合计 | 4679 / 5288 | 5287 / 5288 | 1 |

旧图遗漏 609 个调用。以对象属性承载函数体后恢复 573 个，其中 461 个跨文件。
再为独立的函数表达式建立声明，恢复 35 个，其中 12 个跨文件。按包裹函数的语法结构分组，
直接返回占 21 处，数组元素占 7 处，括号表达式占 6 处，赋值占 1 处。
1.13.17 剩下的 1 处是 `await f<T>(...)`。解析器把 `await` 归入了被调用表达式，
导致调用范围起点与编译器参照不一致。1.13.18 将调用和等待结果分开记录，同一语料命中 5288 / 5288。

旧图已命中的调用全部保留。按来源文件和目标声明去重后，跨文件 Document → Symbol 依赖
仍为 4402 / 4402。新增信息是具体由哪个声明在哪个位置发起调用。

## 执行

需要 Node.js 20+、npm，以及公共评测入口要求的 Go 工具链。首次安装只下载锁定的编译器：

```sh
make setup-typescript-corpus
make test-typescript-corpus
make test-corpus CORPUS=pi
make test-typescript-corpus \
  CORPUS_BASELINE_DIR=/path/to/reviewed-report \
  CORPUS_REPORT_DIR=/path/to/new-report
```

默认报告分别写入 `.corpus-results/doctor/` 和 `.corpus-results/pi/`，包含 `summary.md`、`report.json`、`oracle.json` 和 `graph.json`。
`make test-corpus` 评测项目清单中的所有仓库；`make test` 只跑本地参照器和库契约，不下载真实项目。
`make test-corpus NODE=/path/to/node` 可指定参照器的 Node。

参照契约覆盖别名、重导出、workspace exports、简写属性、UTF-8 位置、构造函数、计算属性、
合并声明歧义、缺失依赖、动态分派、语法失败，以及错误 exact 注入和删除输出后分母不变。
真实源码差异应先核对参照，再缩减为解析器契约测试。


组织身份、源码贡献、直接成员以及可由当前 profile 确定的源码模块导入，现由公共 corpus 评分器
单独评估；同端点的不同关系和不同发生位置保留独立分母。身份与显式重评规则见[真实仓库评测](corpus.md)。
