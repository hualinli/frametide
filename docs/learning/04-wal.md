# 第四讲 · 点赞事务提交时，哪些数据已经落盘？

[第三讲](03-hot/README.md)观察了堆与索引版本。本篇沿用该实验和 Medium 基线，讨论 PostgreSQL 18 默认持久化配置下的本地提交。以下假设 fsync、full_page_writes 和 synchronous_commit 均开启，存储设备正确实现同步请求，无同步备库。

## 一次提交的边界

[评论 Worker](../../internal/interaction/postgres/comments.go)在同一事务内推进进度、锁定有效目标、增删点赞关系并更新净计数。一次事务可以修改许多页。每个改动都会让相应共享缓冲页变脏，相关日志记录按位置写入 WAL 流。LSN 标识这条流中的字节位置。

1. 修改堆页和索引页，产生对应的 WAL。缓冲区中的页已经变了，其他事务能看见哪些版本仍由 MVCC 决定。
2. 对持久化数据页，写出该页之前必须保证 WAL 至少持久化到该页要求的位置。即使事务还没提交，脏页也可能因缓冲区淘汰而被写出。
3. 提交写事务时记录提交结果，并等待本地 WAL 刷到覆盖提交记录的位置。此时不必逐个等待该事务修改的堆页、索引页落盘。[WAL 先行规则](https://www.postgresql.org/docs/18/wal-intro.html)使恢复时可以重做缺失的修改。
4. 如果数据页先写出、事务却未提交，恢复后未提交版本不可见。反过来，若提交日志已持久化而数据页尚未写出，恢复可以从 WAL 重做。若提交成功后连接断开，调用方仍可能不知道结果。项目用同事务进度和关系幂等来处理重试，不能盲目再次累加。

HTTP 点赞受理、Worker 的数据库事务提交、客户端看到更新是三个时间点。API 写入 Redis 后的响应并不承诺 PostgreSQL 已执行完这笔事务。

## Group Commit 与业务批次

假设三个提交记录的结束位置分别为 100、160、210。若一次同步覆盖到 210，三个等待者都能满足本地刷盘条件。若第一轮只覆盖到 100，后两笔仍要等待后续刷盘。并发请求有机会共享同步成本，低并发下没有固定合并比例。默认 commit_delay 为零也可以发生组提交。[WAL 配置](https://www.postgresql.org/docs/18/wal-configuration.html)讨论了主动等待更多提交者的代价。

Worker 批处理发生得更早。同一批同一评论的 80 次新增与 79 次取消可以合并成一次净更新。Group Commit 只能让不同事务共享刷盘，已经产生的版本、索引项、锁和 WAL 仍在。评估逐请求事务时，还要看连接占用、锁等待、CPU 和日志量。

## 脏页、检查点和整页镜像

后台写进程为缓冲区复用预先写出部分脏页，必要时业务进程自己也会写。检查点进程分摊写入和同步工作，完成检查点后，崩溃恢复可从相应 redo 位置开始。检查点进行时仍允许写入，结束时仍可能有新的脏页。

常规配置下，一个已有页面在检查点后的首次修改可能记录整页镜像，防止崩溃时页只写了一部分。一次点赞可能碰到堆页与多个索引页。频繁检查点可能增加整页镜像和 WAL，增大检查点间隔则可能延长恢复。max_wal_size 是软目标。详见[检查点和 WAL 参数](https://www.postgresql.org/docs/18/runtime-config-wal.html)。

## 用项目数据检验推断

[采集脚本](../../scripts/bench-profile.sh)保存 pg_stat_statements 的调用次数、累计执行毫秒、共享页命中、读入、WAL 字节和 SQL 前缀。下表均为单个 VALUES 元组形状的评论计数 UPDATE。

| 来源 | 调用 | WAL 字节 | 每次约多少字节 |
|---|---:|---:|---:|
| [第三讲单条实验](03-hot/versions.txt) | 1 | 479 | 479 |
| [Medium 250](../performance/baseline/medium/mix250-sql.txt) | 305 | 157792 | 517 |
| [Medium 首轮](../performance/baseline/medium/first-sql.txt) | 858 | 10028206 | 11688 |

这些是语句统计，不能代替整笔事务的日志量，更不能换算成设备同步次数。首轮与 250 档的差异值得检查整页镜像、数据分布和页分裂。旧报表没有 wal_fpi，也没有逐次检查点时序，不能断言由其中某项造成。两轮数据同样无法证明高峰瓶颈在刷盘。

## 下次复核时的只读采样

在同一实例负载窗口前后各执行一次，每次使用新事务。确认统计未重置，再对累计值做差。查询使用 PostgreSQL 18 的[统计视图](https://www.postgresql.org/docs/18/monitoring-stats.html)。

~~~sql
SELECT name, setting FROM pg_settings
WHERE name IN ('fsync','synchronous_commit','full_page_writes',
               'wal_sync_method','track_wal_io_timing','checkpoint_timeout','max_wal_size');

SELECT queryid,calls,wal_records,wal_fpi,wal_bytes,shared_blks_dirtied
FROM pg_stat_statements
WHERE dbid=(SELECT oid FROM pg_database WHERE datname=current_database())
  AND query LIKE 'UPDATE comments c SET likes%';

SELECT wal_records,wal_fpi,wal_bytes,stats_reset FROM pg_stat_wal;
SELECT num_timed,num_requested,buffers_written,write_time,sync_time,stats_reset
FROM pg_stat_checkpointer;
SELECT backend_type,writes,write_time,fsyncs,fsync_time,stats_reset
FROM pg_stat_io WHERE object='wal';
~~~

第二条需启用 pg_stat_statements。按 queryid 比较单位调用的日志和整页镜像，再看实例总量和检查点。时间列依赖计时设置，同步方式也会影响 fsync 计数。实例级数据包括其他事务，不能把它全部归到点赞 Worker。保留持久化配置，先验证批内合并和索引范围的收益。
