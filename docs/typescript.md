# TypeScript 从 checker 证据到调用目标

`context.store.add(["two", "three"]).flush()` 包含两次调用。第一处需要回答两个问题。
`add` 具体执行哪段方法体？这组实参使它返回什么类型？[类方法重载案例](../tests/cases/testdata/typescript/calls/method-overloads/)让两个问题的答案可以分别验证。

```ts
class Store {
  add(item: string): Single
  add(items: readonly string[]): Batch
  add(input: string | readonly string[]): Single | Batch {
    return typeof input === "string" ? new Single() : new Batch()
  }
}
```

## SDK 的三个层次

1. **Parser** 按文档生成 AST。[提取器](../internal/language/adapters/ecmascript/extract.go)给两个签名和一个实现分别登记名称、声明范围、参数作用域和引用。
2. **Binder** 提供同一文件里的符号归属。[单文件投影](../internal/language/adapters/ecmascript/syntax.go)按符号检查声明组。
   相同的拼写可能来自另一个类、静态侧或实例侧，不能单独证明它们共用实现。
3. **Program 与 checker** 结合项目输入在使用位置回答名称、类型、签名和成员问题。
   [虚拟项目](../internal/language/adapters/ecmascript/tsprogram/provider.go)把已提供的仓内源码和依赖声明分别放在 `/src/` 与 `/node_modules/`，
   再加入 SDK 自带的标准库。宿主只暴露本次输入。补入一份声明后，原来的 AST 位置可以得到不同的类型证据。

## 如何转换为 Compiler IR

[重载检查](../internal/language/adapters/ecmascript/tsprogram/member.go)要求同一类中的签名连续出现，最后只有一个方法体。
前端把实现序号放在 `Facts.DeclarationGroups` 首位，后面保留各签名的序号。[符号索引](ir.md#声明与符号身份)由此得到一个逻辑符号、三个可导航声明。
共享成员查找和方法名候选查找只把实现交给分派。接口里只有多个签名时，这条规则无法给出实现。

| 使用位置 | 调用目标 | 后续成员依据 |
|---|---|---|
| `store.add("one")` | `Store.add` 的方法体 | checker 选中的签名返回 `Single`，可以继续选择 `inspect` |
| `context.store.add(["two", "three"])` | 同一个方法体 | checker 选中的签名返回 `Batch`，可以继续选择 `flush` |

[接收者适配](../internal/language/adapters/ecmascript/receiver_evidence.go)把 SDK 给出的源码位置映射到本轮声明引用。
类型空间、值空间和命名空间分别检查。例如 `import type` 可以解释注解，不能证明运行时构造调用。
对于调用方提供的依赖，[外部声明检查](../internal/language/adapters/ecmascript/tsprogram/ambient.go)可以确认来源，
直接调用还要核对调用方式和签名。外部来源不会创建仓内声明节点。

## 如何参与 Pipeline

[ECMAScript 计划](../internal/language/adapters/ecmascript/adapter.go)同时服务 [JavaScript](javascript.md) 和 [TSX](tsx.md)。
`Prepare` 提交模块目标和导出，跨文件链接后由 `Link` 绑定导入与继承。
`Bind` 先建立名称绑定，再按成员位置批量查询 checker，把结果写入选择和引用。
`PrepareCalls` 准备写入、可达定义和接收者操作数。
共享[调用解析](pass.md#调用解析的证据)还要考虑属性替换、实参传递和返回的函数值，避免从函数类型直接推断执行体。

## 验证与维护

运行 `make test-cases CASE=typescript/calls/method-overloads`。签名仍须可导航，两次调用都只指向实现，后续调用各自命中正确的类。
可用 `DUMP_AFTER="call resolution"` 查看调用阶段的结果。

重载到源码端点的选择属于 CodeGraph。检查 SDK 恢复行为时，可以单独构造含未知输入的 `Promise.all([missing, pending])`，
对照固定元组的输入与输出槽位。[当前补充](../internal/language/adapters/ecmascript/tsprogram/binding_input.go)只在选中内嵌元组重载并能独立确认槽位时使用，
不推广到任意同名函数。若 SDK 能直接保留这些槽位，先用[参数测试](../internal/pass/pipeline/arguments_test.go)验证再删除补充。
更多边界见[声明环境](languages.md#声明环境)和[静态分析的边界](static-analysis-limits.md)。
