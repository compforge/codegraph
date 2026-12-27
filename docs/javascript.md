# JavaScript 从模块导出到运行时调用

在[转导出案例](../tests/cases/testdata/javascript/imports/reexport/)中，调用方写的是 `run`，实现函数叫 `work`。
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

[注册表](../internal/language/registry.go)保留 `javascript` 文档标识，用 `CompileAs` 让它与 TS、TSX 共享 TypeScript 编译单元。
[解析器](../internal/language/adapters/ecmascript/adapter.go)按路径选择脚本种类，[项目 checker](../internal/language/adapters/ecmascript/tsprogram/program.go)开启 `AllowJs`。
即使源码没有类型注解，SDK 也能提供词法符号、对象字面量的属性和可推导的成员类型。

SDK 在当前程序内选择声明。CodeGraph 还要记录导入途经的文件、导入项的本地名字、值的写入，以及这些证据适用于哪次读取。
例如把 `run` 作为返回值读出，并不意味着当前函数执行了 `work`。

## 如何转换为 Compiler IR

1. [模块提取](../internal/language/adapters/ecmascript/syntax.go)保留导入说明符、原名、别名和各自范围。
   `api/index.js` 中的导出项可以独立导航，直接导入的文档目标仍是 `api/index.js`。
2. [导出解析](../internal/language/adapters/ecmascript/exports.go)和共享导出表连接 `run` 与原声明。
   `start` 中的 `Call` 和 `load` 中的 `Reference` 使用同一目标，分别产生 `calls` 和 `reads`。
3. [值流提取](../internal/language/adapters/ecmascript/flow.go)记录表达式的输入，保留函数值经过局部变量或对象属性的路径。
   例如 `obj.send = replacement` 之后再执行 `obj.send()`，属性声明可以解释属性名，调用目标还取决于能到达该位置的写入。

## 如何参与 Pipeline

[ECMAScript 的 Pass 计划](../internal/language/adapters/ecmascript/adapter.go)在 `Prepare` 解析模块目标并登记导出。
共享的 `link exports` 完成后，`Link` 才能沿别名绑定导入。`Bind` 处理名称、成员和引用，按需请求 checker 证据。
`PrepareCalls` 准备控制流、到达定义和接收者操作数。

[调用解析](pass.md#调用解析的证据)依次执行 `ResolveMutableMembers`、`BindArguments` 和 `DispatchValues`。
调用方提供的模块映射与 checker 选择冲突时，适配器会拒绝冲突的项目证据。计算属性缺少稳定的键时，也不能按同名方法猜测实现。

## 验证与维护

运行 `make test-cases CASE=javascript/imports/reexport`，检查 `start → work` 的调用、`load → work` 的读取和经过中间模块的文档依赖。
模块路径与运行时值流的组合由 CodeGraph 负责。
一个适合单独检查 SDK 的例子是 `{run: (function () { return this.item })}`。
当前[接收者补充逻辑](../internal/language/adapters/ecmascript/tsprogram/projection.go)只处理缺少上下文类型、没有显式 `this` 的特定括号形态。
升级 SDK 时，应直接比较去掉括号前后 `this` 的类型，确认上游已能处理后再删除补充逻辑。
