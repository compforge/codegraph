# Go 从语法树到包级绑定

[方法值案例](../tests/cases/testdata/go/calls/method-values/)里，四个调用最终都指向另一份文件中的 `Queue.Send`。
直接调用可以靠接收者类型找到声明。函数值经过赋值后，编译器还要回答该值从哪里来。

```go
func Use(q lib.Queue) {
    q.Send()
    _, Send := q, q.Send
    Send()
    copy := Send
    copy()
    dispatch := lib.Queue.Send
    dispatch(q)
}
```

## SDK 能回答什么

[单文件提取](../internal/language/adapters/golang/extractor.go)用 `go/parser` 和 `go/ast` 确定声明、表达式形状和词法位置。
`token.Pos` 只在相应的 `FileSet` 里有意义，写入 [IR](ir.md) 前要换成原始文档内的字节范围。
看到 `q.Send` 可以记录选择器和接收者，单看这个语法节点还无法区分字段、方法值和方法表达式。

[包级检查器](../internal/language/adapters/golang/checker.go)为本轮编译创建自己的 `FileSet` 和包视图。
`go/types.Info` 中的 `Defs`、`Uses` 连接标识符和对象，`Selections` 描述成员选择，`Instances` 记录泛型实例化。
例如 `q.Send` 绑定了接收者，`lib.Queue.Send` 需要将接收者作为显式实参传入。
两者的函数类型不同，方法声明身份相同。

## 如何转换为 Compiler IR

| 来源 | IR 中保留的事实 | 仍待回答的问题 |
|---|---|---|
| [函数和方法声明](../internal/language/adapters/golang/extract.go) | `Declaration` 记录声明、名称、签名范围以及接收者线索 | 接收者类型可能在同包的另一份文件中 |
| [调用语法](../internal/language/adapters/golang/extract_calls.go) | `Call` 保留被调用位置、表达式和类型实参范围 | `T(x)` 是类型转换还是一次调用 |
| 包内对象与选择器 | 按路径和声明名称位置映射到 `Ref`，成员选择保留接收者和候选 | 接口方法在该位置可能由谁实现 |
| [函数值绑定](../internal/language/adapters/golang/callables.go) | 保存可达声明和绑定依据 | 当前写入能否唯一解释读取位置的函数值 |

CodeGraph 在包导入器里执行输入边界。只有本轮已接纳且唯一匹配的生产包能满足导入。测试包视图可以包含测试文件，
其他包导入它时仍只看到生产声明。这样，补入一个同包文件可以改变绑定，单文件缓存中的旧事实仍可复用。

## 如何参与 Pipeline

[Go 的 Pass 计划](../internal/language/adapters/golang/passes.go)为每个编译单元创建独立的 checker。
`Link` 先处理导入、接收者归属和类型关系。`Bind` 再核对契约、名称、签名、函数值和成员。
`PrepareCalls` 将后续需要的检查结果交给共享调用解析，后续步骤不再依赖 Go AST 指针。

在[调用解析](pass.md#调用解析的证据)中，`ResolveChecked` 先消费已检查的直接调用。
`BindInterfaceArguments` 和 `DispatchInterfaces` 结合实参判断接口分派，`DispatchCallbacks` 处理回调。
上例的 `q.Send()` 使用 `receiver_type`，`copy()` 使用 `callable_binding`。仅知道某个参数类型是 `func()` 无法推出它指向 `Queue.Send`。

## 验证与维护

运行 `make test-cases CASE=go/calls/method-values`，同时检查目标和证据。
若目标丢失，先在 [Go 模块与包配置](../internal/language/adapters/golang/manifest.go)确认输入，再看 checker 的对象是否能映射回源码。
快照准入、测试视图和跨调用传播属于 CodeGraph。若同一份合法包直接交给 `go/types` 也得到错误的选择器，再提炼成标准库复现。
更多边界见 [Go 能力说明](languages.md#go)。
