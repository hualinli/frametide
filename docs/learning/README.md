# FrameTide 后端学习笔记

基线为 90d11c3。先看[性能定位复盘](00-diagnosis.md)，再读[第一讲：B+Tree、LATERAL 与关注流 Top-N](01-feed/README.md)。[原始压测报告](../performance/baseline/README.md)记录环境与口径，[M6 设计](../m6.md)记录当时的选型。

沿着下面四个问题回顾项目，后面三项是待深入的专题。

[第二讲：MVCC、扫描与三种连接](02-mvcc-joins/README.md)沿用第一讲的数据，另用一次性关注表验证回表。

[第三讲：UPDATE、HOT 与索引膨胀](03-hot/README.md)跟踪评论点赞更新，观察长快照、VACUUM 和索引重建。

1. [为什么同样取 21 条，执行计划却相差几十倍？](01-feed/README.md) 阅读联合索引、Nested Loop、窗口和执行计划。
2. 写入打散到 64 个计数分片后，读一页卡片需要合并多少行？从[计数模块](../../internal/counter/postgres/count.go)与[收藏聚合](../../internal/interaction/postgres/read.go)入手。
3. 如何在不放松权限复核的前提下划分聚合层和独立接口的职责？沿[聚合器](../../internal/feed/aggregate.go)跟踪每次 SQL 的输入、输出与并发边界。
4. API 请求、并行分支、数据库连接和 CPU 各自限制了什么？结合[准入规则](../protection.md)与[基线](../performance/baseline/medium/overview.csv)设计控制变量实验。

复习方法：先遮住计划，根据谓词和排序猜测会用哪个索引，再核对实际行数、循环和缓冲页。最后改变一个前提，比如将最近十万条视频都换成未关注作者的投稿，检查结论是否还成立。

[第四讲：WAL、组提交与检查点](04-wal.md)追踪点赞事务的持久化路径和基线数据。
