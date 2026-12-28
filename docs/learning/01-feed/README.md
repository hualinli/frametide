# 第一讲 · B+Tree 和 LATERAL 如何决定关注流 Top-N 的成本

先猜一个结果：同样取最新 21 条，关注 5000 人时，数据库应该逐个找这 5000 位作者，还是从平台最新一条视频开始往回翻？答案取决于最近一段时间线上有多少条作品来自这些作者。下文用项目的真实执行计划验证。

## 1. 先确定查询语义

[Reader](../../../internal/feed/read.go) 负责选择路径，[timeline](../../../internal/feed/postgres/read.go) 获取候选，[Aggregator](../../../internal/feed/aggregate.go) 返回卡片。只看当前关注且非自己的作者，作品必须已发布、公开、审核正常、有首次公开时间。按首次公开时间降序，时间相同按 ID 降序。返回 20 条，多取 1 条判断是否还有下一页。用第 20 条做游标，第 21 条是下一页的第一条。

第二页在下文每条 SQL 的视频过滤处加入：

```sql
AND (v.first_public_at, v.id) < ($2, $3)
```

这个字典序比较同时处理“更早”和“同一时刻但 ID 更小”。如果只比较时间，会跳过同一时刻尚未返回的作品。只用 ID 排序也不行，草稿创建先后和首次公开先后可以不同。翻页时必须先排除游标之前的内容，再做每作者截断或编号。

## 2. PostgreSQL 的 B-tree 到底存了什么

PostgreSQL 将索引类型命名为 B-tree。可以用 B+Tree 理解它：内部页用分隔键和向下指针导航，叶页按比较规则排列键与堆元组位置，页面之间有兄弟链接。下面只画叶层的逻辑顺序，实际一个作者可以跨页，一页也可包含多个作者。

```text
                         根页
                    /           \
                内部页           内部页
                /    \               \
叶页    [A,12:00,9] ↔ [A,10:00,8] ↔ [B,13:00,7] ...
           ↓               ↓               ↓
堆表    (block,slot)    (block,slot)    (block,slot)
```

键是 (作者升序，时间降序，ID 降序)。B 的 13:00 在 A 的 10:00 后面，因为先比较作者。给出 author_id=A，数据库可从根定位 A 的区间，再按叶页顺序读取；带游标时可在这个区间内进一步定位。索引中相邻不代表堆表中相邻。根页、内部页和部分叶页通常可重复命中缓存，但索引比较、页访问、过滤和可见性判断仍消耗 CPU。

查看 [M6 的迁移](../../../db/migrations/000007_following.up.sql) 和 [M3 的迁移](../../../db/migrations/000003_video.up.sql)：

```sql
CREATE INDEX videos_author_timeline
ON videos(author_id, first_public_at DESC, id DESC)
WHERE first_public_at IS NOT NULL AND status='published';

CREATE INDEX videos_latest
ON videos(first_public_at DESC, id DESC)
WHERE status='published' AND visibility='public' AND moderation='normal';
```

- 作者索引把同一作者放在一起，适合先限定作者再取最近作品。它还服务于收件箱重建，私密但曾经公开的作品可能要保留内部候选，重新公开不再次分发。部分谓词不包含 visibility 和 moderation，公开读取仍须核验这两列。本次看到 Index Scan。
- 最新索引提供全站时间顺序，适合直接读取最新流，或边扫边检查是否关注作者。要取 author_id 仍需访问堆表。
- follows 主键 (follower_id,followee_id) 同时支持查询某人的关注集合和给定两人判断是否存在关系。follows_outgoing 也以 follower_id 开头，并包含 followee_id。计划可在两者中选择。
- Index Only Scan 要求可从索引确定所需信息，MVCC 可见性还取决于堆页的可见性映射。看 Heap Fetches 才知道实际回表多少次。普通 Index Scan 的 heap 访问不等于物理磁盘 IO。
- 部分索引只覆盖谓词成立的数据。规划器还须能证明查询条件蕴含该谓词。联合索引前导列决定哪些键连续，不能把“最左前缀”背成缺少首列就绝对不能用索引。

## 3. 三种等价写法

下面 $1 是浏览者 ID。完整可执行的带常量 SQL 位于每个 JSON 顶部 query 字段。

### A. 按作者取局部 Top-K

```sql
SELECT x.first_public_at AS at, x.id
FROM follows f
CROSS JOIN LATERAL (
    SELECT v.first_public_at, v.id
    FROM videos v
    WHERE v.author_id = f.followee_id
      AND v.status = 'published' AND v.first_public_at IS NOT NULL
      AND v.visibility = 'public' AND v.moderation = 'normal'
    ORDER BY v.first_public_at DESC, v.id DESC
    LIMIT 21
) x
WHERE f.follower_id = $1 AND f.followee_id <> f.follower_id
ORDER BY at DESC, x.id DESC
LIMIT 21;
```

LATERAL 允许右边的 FROM 子查询引用左边已经出现的 f。每个左侧作者都得到自己的 LIMIT。右侧若没有合格作品，CROSS JOIN LATERAL 不输出该作者；需要保留零作品作者做报表时才考虑 LEFT JOIN LATERAL (...) ON true。整个候选查询只有一次客户端往返。

证明：一个作者排在第 22 的作品，前面已经有 21 条同作者、同过滤条件、严格更靠前的作品，所以不可能属于全局前 21。每位作者取前 21 后再取全局前 21 是安全的。若业务改成按作者去重、打散、推荐分重排，需重新证明。把可见性过滤移到内层 LIMIT 之后也会破坏结论。

设 F 为关注数，mᵢ 为第 i 位作者在本页游标之后的合格作品数，候选量为 Σ min(21,mᵢ)，不超过 21F。这个上界约束输出给外层的行数。若作者有大量私密或下架视频，为得到 21 条合格作品可能访问更多记录。全局 top-N heapsort 只需维持很小的堆，但仍须读完所有候选。

### B. 普通 JOIN 直接算全局 Top-K

```sql
SELECT v.first_public_at AS at, v.id
FROM follows f JOIN videos v ON v.author_id=f.followee_id
WHERE f.follower_id=$1 AND f.followee_id<>f.follower_id
  AND v.status='published' AND v.first_public_at IS NOT NULL
  AND v.visibility='public' AND v.moderation='normal'
ORDER BY v.first_public_at DESC, v.id DESC
LIMIT 21;
```

优化器可从关注关系开始，也可从最新视频开始。第二种方法保留全局顺序，找到 21 条后直接停止，无需额外排序。若近期视频中每条独立命中的概率为 p，粗略期望检查 21/p 条。这只是直觉模型；突发投稿、时间聚集和游标深度会改变局部命中率。读的是“当前时间段的密度”，粉丝数或关注数量本身无法保证密度。

### C. 窗口函数先编号，再做全局截断

```sql
SELECT ranked.first_public_at AS at, ranked.id
FROM (
    SELECT v.first_public_at, v.id,
           row_number() OVER (
               PARTITION BY v.author_id
               ORDER BY v.first_public_at DESC, v.id DESC
           ) AS rn
    FROM follows f JOIN videos v ON v.author_id=f.followee_id
    WHERE f.follower_id=$1 AND f.followee_id<>f.follower_id
      AND v.status='published' AND v.first_public_at IS NOT NULL
      AND v.visibility='public' AND v.moderation='normal'
) ranked
WHERE rn<=21
ORDER BY at DESC, ranked.id DESC
LIMIT 21;
```

PARTITION BY 定义编号重新开始的位置，不会像 GROUP BY 那样把每组压成一行。窗口内排序与最终展示排序不同。PostgreSQL 可把 rn<=21 转成 WindowAgg 的 Run Condition，减少无用的窗口计算与输出。底层仍可能要继续读取当前作者剩余记录来找到分区边界。看 WindowAgg 下方的输入量才能判断。窗口函数适合需要组内排名、前后行比较、累计值或每组保留不同名次的需求。只取全局 Top-K 时，普通 JOIN 已能表达完整语义。

## 4. 同库、同快照、相同结果

PostgreSQL 18.6，保留的 Medium 库，4 个用户，2 页，3 种方法。先逐行校验 21 个时间与 ID 完全相同，检查第 20 条游标、下一页首条和无重叠，再轮换执行 9 次 EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)，共 216 次。下表是执行毫秒中位数，斜线左为首页、右为第二页。不含规划、网络、鉴权和卡片装配。数据已在校验时预热，单连接非并发。没有强制计划。

| 用户编号 | 关注 | LATERAL | 普通 JOIN | ROW_NUMBER |
|---|---:|---:|---:|---:|
| 5211 | 23 | 0.053 / 0.045 | 0.046 / 0.040 | 0.068 / 0.059 |
| 10 | 150 | 0.263 / 0.269 | 0.235 / 0.236 | 0.356 / 0.353 |
| 6 | 1000 | 1.691 / 1.706 | 0.710 / 1.114 | 2.311 / 2.290 |
| 8 | 5000 | 16.809 / 14.000 | 0.265 / 0.388 | 24.293 / 24.984 |

**数据边界决定解释方式。** 现场检查显示有公开作品的 10 万位作者中，每人最多 5 条。所有人的局部 LIMIT 21 都没有真正截断。该数据集适合暴露按作者定位的成本，却不能检验高产作者下局部截断的收益。1000 和 5000 关注是特意选择的边界账号，常规发生器不会挑中。大关注用户正常还会优先尝试混合查询。

### 150 关注：先看哪些节点重复执行

[原计划](plans/10-1-lateral.json)可简化为：

```text
Limit 21
  Sort: top-N heapsort
    Nested Loop                  rows=601 loops=1
      Index Only Scan follows_outgoing  rows=150 loops=1
      Limit                      rows=4.01 loops=150
        Index Scan videos_author_timeline  rows=4.01 loops=150
```

先从下往上看数据量，再从上往下看谁能提前停止。150 次作者查找，平均 4.01 行，父节点实际 601 行。行数是每循环平均值，显示时有舍入。Sort 的实际输出 21 不能解释为只读了 21。根节点 shared hit 1072，已含子树，不能把各层重复相加。

[普通 JOIN](plans/10-1-join.json)同样扫描 150 次作者索引、处理 601 条，少了每组 Limit；[窗口计划](plans/10-1-window.json)还包含 Incremental Sort 和 WindowAgg。此处三者差距很小，不能用微秒差得出通用优劣。

### 5000 关注：优化器换了起点

| 计划 | 关键节点 | 逻辑页命中 |
|---|---|---:|
| [LATERAL](plans/8-1-lateral.json) | 5000 次作者索引查找，20002 条候选，top-N | 35513 |
| [普通 JOIN](plans/8-1-join.json) | videos_latest 顺序读 332 条，检查关注关系 332 次，命中 21 即停 | 1018 |
| [窗口](plans/8-1-window.json) | 并行 Seq Scan 与 Hash Join，分组排序、Gather Merge、WindowAgg，再全局 top-N | 10236 |

LATERAL 的 Memoize 有 5000 次 miss，关注边唯一，复用不了作者结果。普通 JOIN 的 Memoize 也有 332 次 miss，但只需这些检查。1000 关注的 JOIN 要读 [1269 条](plans/6-1-join.json)，同一平台时间线中这个账号命中更稀疏。窗口计划里 Seq Scan 的 rows 约 133334、loops=3，参与者合计约 40 万条合格视频；不是读了三遍整表。页数更少也可能更慢，须同时看行数、排序、并行协调和 CPU。

## 5. 为什么 M6 当初选 LATERAL

[当时的实验](../../../experiments/m6/README.md)用了每位作者 40 条、每页 20 条的精简模型，4 并发、客户端 P95。10 关注时普通 JOIN 24.882 ms，LATERAL 0.311 ms。5000 关注时两者反转为 0.374 和 26.540 ms。给时间线顶部插入 10 万条未关注作者的作品后，5000 关注的普通 JOIN 从[扫 99 条](../../../experiments/m6/plan-5000-join.txt)变成[扫 100099 条](../../../experiments/m6/yesplan-5000-join.txt)，P95 升至 18.365 ms。新的时间段里连一条都命不中，索引顺序正确也无法跳过这段无关作品。

还有计划复用的影响。在 M6 的 10 关注首页，[定制计划](../../../experiments/m6/custom.csv)普通 JOIN P95 0.622 ms，[通用计划](../../../experiments/m6/generic.csv)为 23.451 ms，LATERAL 分别为 0.369 和 0.452 ms。不能假定当前 Go 连接池每次都执行本次带常量的 EXPLAIN 计划。M6 与 Medium 的统计口径不同，只在各自实验内比较。

因此选择依据是小关注集合能直接限定作者集合，单作者取数可提前停止，对无关作者的突发投稿不敏感。大关注集合用有限收件箱加头部作者拉取，冷启动和深页仍保留 SQL 回源。100 是当前策略阈值，不是从四个样本推导出的数学交点。

## 6. 复现与自测

[原始样本](plans/runs.csv)包含执行时间、缓冲页和输出行数。[脚本](compare.py)使用已启动的 Medium PostgreSQL。在仓库根目录执行以下命令，仅启动 PostgreSQL。脚本会在自己的 plans 目录输出文件，建议复制到临时目录跑，避免覆盖基线。

```bash
export BENCH_SCALE=medium BENCH_PORT=25433
export FT_DEV_PASSWORD="$(cat .bench/medium/password)"
docker compose -p frametide-bench-medium -f deploy/bench/compose.yaml up -d --no-deps --wait postgres
tmp=$(mktemp -d)
cp docs/learning/01-feed/compare.py "$tmp/"
python3 "$tmp/compare.py"
docker compose -p frametide-bench-medium -f deploy/bench/compose.yaml down
```

每组保存执行时间位于中位数的真实 JSON。先看 Query 和 Plan Rows，猜测驱动表；再找 Actual Rows、Actual Loops、Index Cond、Filter、Heap Fetches、Sort Method、Shared Hit/Read Blocks。节点时间包含其子树，不能把整棵树的时间直接相加。shared read 表示读入 PostgreSQL 缓冲区，不保证发生物理磁盘 IO。

试着回答：若一位作者独占最新 100 条，局部只取 10 条有什么错？若主排序相同但局部省略 ID，会发生什么？若每位作者均不足 21 条，为什么 LATERAL 仍然要循环？若排名变成每位作者最多 2 条，窗口函数与 LATERAL 分别要改哪一行？

进一步阅读 PostgreSQL 18 官方文档：[B-tree 实现](https://www.postgresql.org/docs/18/btree.html)、[多列索引](https://www.postgresql.org/docs/18/indexes-multicolumn.html)、[索引与排序](https://www.postgresql.org/docs/18/indexes-ordering.html)、[索引覆盖与可见性](https://www.postgresql.org/docs/18/indexes-index-only-scans.html)、[LATERAL](https://www.postgresql.org/docs/18/queries-table-expressions.html#QUERIES-LATERAL)、[窗口函数](https://www.postgresql.org/docs/18/tutorial-window.html)、[EXPLAIN](https://www.postgresql.org/docs/18/using-explain.html)。
