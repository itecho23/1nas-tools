# Platforms

平台包是纯数据；核心逻辑只依赖 Host 能力模型，不写 OS 分支。检测顺序见
docs/product/v1-solution-design.md §3.6。

第一迭代提供三个 Tier 1 平台的示例包（synology / istoreos / fnos），
用于初始化与 Doctor 的路径、保留端口和专项检查配置。
