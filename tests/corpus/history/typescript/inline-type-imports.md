# 内联类型导入与跨文件属性复测

CodeGraph 1.14.57 与 1.14.58 使用同一份 [Doctor 快照](../../projects/typescript/doctor/project.toml)、
578 个源码文件和 TypeScript 5.6.3。评测器、输入和评分口径保持一致。

两个文件同时使用普通导入和内联类型导入指向同一个 workspace 包。
此前默认适配器只改写了普通导入的模块名，checker 无法确认两处映射一致。
冲突沿导入关系传播，35 个文件跳过了成员查询。修复后按位置映射两种导入，真实冲突仍会阻止查询。

| 指标 | 1.14.57 | 1.14.58 |
|---|---:|---:|
| 跨文件 Symbol 对 | 13106/14770 | 14141/14770 |
| 跨文件引用位置 | 16476/18774 | 17850/18774 |
| 跨文件引用的其他目标 | 5 | 5 |
| Document 对 | 2473/2512 | 2512/2512 |
| Directory 对 | 581/585 | 585/585 |
| 属性引用位置（含文件内） | 12307/14985 | 13766/14985 |
| 单处引用最大候选数 | 7 | 9 |

新增 1035 对跨文件 Symbol 依赖，原有命中全部保留。文件和目录的覆盖率只针对参照中可判定的有向对。
同一对文件可以由多条不同的 Symbol 依赖支撑。

## 候选数复核

与 1.14.57 比较时，唯一触发的门禁是 `references: target-set expansion needs review`。
在 [固定源码](https://github.com/compforge/doctor/blob/2c6dd6edaf045ce126f3ad176d5036e68407561c/cli/src/command/plugin-command-capabilities.ts)
中，循环从多个只读数组读取对象。仅以下三个位置超过原最大值，均为同文件内的 `constrained` 读取。

| 属性 | UTF-8 字节区间 | checker 声明数 | 图中目标数 |
|---|---|---:|---:|
| `scope` | [6171, 6176) | 9 | 9 |
| `name` | [6234, 6238) | 9 | 9 |
| `requirement` | [6401, 6412) | 9 | 9 |

常规参照将这三处记作 `multiple_declarations`，不计入唯一目标命中。
复核时对每个属性标识符调用 `checker.getSymbolAtLocation`，枚举 `declarations`，
将声明名的 UTF-16 位置转换为 UTF-8 字节范围，连同文件路径与 `reads` 的目标逐一比较。
三组目标集合完全一致。保留原门禁和旧基线，避免后续出现未经审定的候选扩张。
