package bootstrap

import (
	"context"
	"frametide/internal/delivery"
	"time"

	"frametide/internal/feed"
	"frametide/internal/feed/inbox"
	feedpg "frametide/internal/feed/postgres"
	"frametide/internal/platform/monitor"
	"github.com/twmb/franz-go/pkg/kgo"
)

func feedConfig() (feed.Config, error) {
	c := feed.Defaults()
	for _, v := range []struct {
		key string
		dst *int
		max int
	}{
		{"FT_FEED_SMALL", &c.Small, 100000}, {"FT_FEED_PROMOTE", &c.Promote, 10000000},
		{"FT_FEED_FAN_BATCH", &c.FanBatch, 5000}, {"FT_FEED_CAPACITY", &c.Capacity, 2000}, {"FT_FEED_WINDOW", &c.Window, 2000},
	} {
		n, e := setting(v.key, *v.dst, v.max)
		if e != nil {
			return c, e
		}
		*v.dst = n
	}
	ttl, e := setting("FT_FEED_TTL_SECONDS", 3600, 604800)
	c.TTL = time.Duration(ttl) * time.Second
	return c, e
}
func RunFeedWorker(ctx context.Context) error {
	cfg, err := feedConfig()
	if err != nil {
		return err
	}
	db, pool, err := openDB(databaseURL(), monitor.New(), "FEED", 4)
	if err != nil {
		return err
	}
	defer pool.Close()
	cache, err := cacheClient()
	if err != nil {
		return err
	}
	defer cache.Close()
	const group = "frametide-following-v1"
	client, err := kgo.NewClient(kgo.SeedBrokers(brokers()...), kgo.ConsumerGroup(group), kgo.ConsumeTopics(publicationTopic), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()), kgo.DisableAutoCommit(), kgo.BlockRebalanceOnPoll())
	if err != nil {
		return err
	}
	defer client.CloseAllowingRebalance()
	worker := feed.Distributor{DB: feedpg.New(db), Boxes: inbox.Boxes{Client: cache, Config: cfg}, Config: cfg}
	return worker.Run(ctx, client, group, delivery.Postgres{DB: db})
}
