# JavaScript 从模块导出到运行时调用

在[转导出案例](../../tests/cases/testdata/javascript/imports/reexport/)中，调用方写的是 `run`，实现函数叫 `work`。
回答“这份文件依赖谁”和“这次调用执行谁”需要两组证据。

```js
// lib/work.js
export function work() {}

// api/index.js
export {work as run} from "../lib/work"

// app/main.js
import {run} from "../api/index"
export function start() { run() }
export function load() { return run }
```

## SDK 能回答什么

[注册表](../../internal/frontend/registry.go)保留 `javascript` 文档标识，用 `CompileAs` 让它与 TS、TSX 共享 TypeScript 编译单元。
[解析器](../../internal/frontend/ecmascript/adapter.go)按路径选择脚本种类，[项目 checker](../../internal/frontend/ecmascript/tsprogram/program.go)开启 `AllowJs`。
即使源码没有类型注解，SDK 也能提供词法符号、对象字面量的属性和可推导的成员类型。

SDK 在当前程序内选择声明。CodeGraph 还要记录导入途经的文件、导入项的本地名字、值的写入，以及这些证据适用于哪次读取。
例如把 `run` 作为返回值读出，并不意味着当前函数执行了 `work`。

## 如何转换为 Semantic IR

1. [模块提取](../../internal/frontend/ecmascript/syntax.go)保留导入说明符、原名、别名和各自范围。
   `api/index.js` 中的导出项可以独立导航，直接导入的文档目标仍是 `api/index.js`。
2. [导出解析](../../internal/frontend/ecmascript/exports.go)和共享导出表连接 `run` 与原声明。
   `start` 中的 `Call` 和 `load` 中的 `Reference` 使用同一目标，分别产生 `calls` 和 `reads`。
3. [值流提取](../../internal/frontend/ecmascript/flow.go)记录表达式的输入，保留函数值经过局部变量或对象属性的路径。
   例如 `obj.send = replacement` 之后再执行 `obj.send()`，属性声明可以解释属性名，调用目标还取决于能到达该位置的写入。

[类表达式](../../tests/cases/testdata/javascript/calls/class-expressions/)与 TypeScript 共用[构造器提取规则](typescript.md#构造器)。
例如 `const Box = class { constructor() { track() } }` 中，调用 `track` 的是 `Box.class.constructor`。

## 动态键与函数值

```js
function save() {}
function read(raw) {
  const data = JSON.parse(raw)
  const actions = {save}
  actions.save()
  actions[data.action]()
}
```

第一个调用从对象字面量得到函数值。第二个调用的键来自输入，无法证明运行时一定选择 `save`。
即使当前只看到一个自有属性，也不能据此生成确定调用。保留 `actions` 和 `data` 的读取。
键能被静态约束时，可以继续走成员选择。

## 如何参与 Pipeline

[ECMAScript 的 Pass 计划](../../internal/frontend/ecmascript/adapter.go)在 `Prepare` 解析模块目标并登记导出。
共享的 `link exports` 完成后，`Link` 才能沿别名绑定导入。`Bind` 处理名称、成员和引用，按需请求 checker 证据。
`PrepareCalls` 准备控制流、到达定义和接收者操作数。

[调用解析](../compiler/pipeline.md#调用解析的证据)依次执行 `ResolveMutableMembers`、`BindArguments` 和 `DispatchValues`。
调用方提供的模块映射与 checker 选择冲突时，适配器会拒绝冲突的项目证据。计算属性缺少稳定的键时，也不能按同名方法猜测实现。

## 验证与维护

运行 `make test-cases CASE=javascript/imports/reexport`，检查 `start → work` 的调用、`load → work` 的读取和经过中间模块的文档依赖。
模块路径与运行时值流的组合由 CodeGraph 负责。
一个适合单独检查 SDK 的例子是 `{run: (function () { return this.item })}`。
当前[接收者补充逻辑](../../internal/frontend/ecmascript/tsprogram/projection.go)只处理缺少上下文类型、没有显式 `this` 的特定括号形态。
升级 SDK 时，应直接比较去掉括号前后 `this` 的类型，确认上游已能处理后再删除补充逻辑。

## 模块绑定

[TypeScript Go SDK](../../internal/frontend/ecmascript/syntax.go)解析 JS、TS 和 TSX 的模块语法，
从 AST 取得导入路径、别名、类型空间限制和导出修饰符。字符串转义由 SDK 解码，证据保留原文的 UTF-8 字节范围。
混合文件按名称位置关联同一 SDK 提供的声明，避免注释改变声明边界或将初始化表达式内的声明误当作导出。
[转导出测试](../../tests/semantics/module_bindings_test.go)验证类型通配符可以转发类型，不能授予运行时调用目标。
文件以 Module 组织顶层声明；具名、default、namespace import 及显式 re-export 链连接已加载目标。
显式导出优先于星号转导出，星号转导出不传播 default。循环和重复路径由[模块导出表](../compiler/analysis.md#模块导出表)统一求解。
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

[直接读取导出](../../tests/cases/testdata/typescript/imports/awaited-members/)时，`(await import("./api")).label`
已经给出模块路径和成员名。Frontend 把成员位置登记为 `InlineImport`，只在这个位置选择导出。
`(await import("./api")).run()` 沿同一绑定解析调用，无需在局部作用域引入 `run`。
[字符串字面量键](../../tests/cases/testdata/javascript/imports/awaited-members/)与点号访问遵循同一规则。

`import("./api").run()` 在 Promise 上访问成员。运行时决定的路径或键也无法静态确定导出。
赋值和删除不提供读取证据。若继续读取 `(await import("./api")).config.name`，只有 `config` 直接来自模块，
`name` 仍需从接收者的值或类型求解。

对于 `const {run: start} = await import("./api")`，在解构键 `run` 的位置沿模块导出和转导出查找声明。
`start` 保留为局部绑定。在 TypeScript 和 TSX 中，若该成员唯一绑定到导出函数，
`start(...)` 可以沿这条绑定取得调用目标和回调签名。
模块命名空间可以先保存在 `const` 中，再通过静态键解构。
例如 `const [, api] = await Promise.all([other, import("./api")])` 后的 `const {run} = api` 也能定位到同一声明。
只按未被遮蔽的 `Promise.all` 和数组字面量的已知位置建立关联。空位占用下标，展开项及其后续位置不推断。
非字面量路径、可变别名、解构中的计算键、默认值和剩余绑定不提供这种依据。

TypeScript 和 TSX 中的 `import("./api").Profile` 只在该使用位置选择模块导出的 `Profile`，
可以沿转导出找到声明，不在当前作用域引入同名绑定。模块或导出缺失时保留导入与使用位置。
`typeof import("./api")` 保留模块依赖；对 `import("./api").Models.Profile` 这样的多级限定名，
保留模块依赖并报告未支持的限定名，避免误连到当前文件的同名声明。

JavaScript、TypeScript 和 TSX 共用模块链接和项目检查。成员查询见[接收者类型](typescript.md#编译器提供的接收者类型)，参数提取见[调用参数与资源引用](typescript.md#调用参数与资源引用)。
