package main

import (
	"encoding/binary"
	"fmt"
	"github.com/redis/go-redis/v9"
	"os"
	"strconv"
	"strings"
	"time"
)

func bytes8(i int) string { return string(binary.BigEndian.AppendUint64(nil, uint64(i))) }
func cost() {
	raw, e := os.ReadFile("mutation.lua")
	check(e)
	fmt.Println("round,mode,calls,allowed,redis_us")
	for round := 1; round <= 5; round++ {
		for i := range 4 {
			mode := []string{"baseline", "normal", "active", "reject"}[(round+i)%4]
			check(db.FlushDB(ctx).Err())
			src := "local t=redis.call('TIME')\nlocal now=tonumber(t[1])*1000+math.floor(tonumber(t[2])/1000)\n" + string(raw)
			check(db.Set(ctx, "{3}:tail", "0-0", 0).Err())
			if mode != "baseline" {
				code := strings.NewReplacer("KEYS[1]", "KEYS[8]", "KEYS[2]", "KEYS[9]", "return 0", "return -4").Replace(gate)
				src = strings.Replace(src, "for i,k in ipairs(KEYS) do", "for i=1,7 do local k=KEYS[i]", 1)
				src = strings.Replace(src, "local id=redis.call", "now=t[1]*1000000+t[2]\n"+code+"local id=redis.call", 1)
				rate := map[string]int{"normal": -1, "active": 250000, "reject": 0}[mode]
				check(db.Set(ctx, keys[0], rate, 0).Err())
			}
			sha, e := db.ScriptLoad(ctx, src).Result()
			check(e)
			check(db.ConfigResetStat(ctx).Err())
			allowed := 0
			for j := 0; j < 20000; j += 200 {
				cmds, e := db.Pipelined(ctx, func(p redis.Pipeliner) error {
					for i := j; i < j+200; i++ {
						actor := strconv.FormatInt(129124918955606016+int64(i), 10)
						pref := "{3}:" + actor
						ks := []string{"{3}:stream", "{3}:tail", pref + ":pending", pref + ":recent", "rc{3}1" + bytes8(i), fmt.Sprint("{3}:ops:", i%2048), pref + ":legacy"}
						if mode != "baseline" {
							ks = append(ks, keys[:2]...)
						}
						p.EvalSha(ctx, sha, ks, "0-0", actor, "129124918955606019", 1, 0, time.Now().UnixMicro(), "comment", bytes8(i)+bytes8(i)+bytes8(i), bytes8(123), 8, 9000000000000)
					}
					return nil
				})
				check(e)
				for _, cmd := range cmds {
					v, e := cmd.(*redis.Cmd).Int()
					check(e)
					if v == 1 {
						allowed++
					} else if v != -4 {
						panic(v)
					}
				}
			}
			stats, e := db.Info(ctx, "commandstats").Result()
			check(e)
			var calls, us int
			for _, l := range strings.Split(stats, "\n") {
				if strings.HasPrefix(l, "cmdstat_evalsha:") {
					_, e = fmt.Sscanf(l, "cmdstat_evalsha:calls=%d,usec=%d,", &calls, &us)
					check(e)
				}
			}
			if calls != 20000 || mode != "reject" && allowed != calls || mode == "reject" && allowed != 0 {
				panic("invalid benchmark")
			}
			fmt.Printf("%d,%s,%d,%d,%.3f\n", round, mode, calls, allowed, float64(us)/float64(calls))
		}
	}
}
