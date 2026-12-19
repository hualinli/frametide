package main

func extra(m string) {
	switch m {
	case "small":
		small()
	case "capacity":
		capacity()
	case "end":
		endBench()
	case "check":
		verify()
	case "relay":
		relayBench()
	case "fan":
		fanBench()
	case "sparse":
		sql(`WITH outsiders AS (SELECT a,row_number() OVER (ORDER BY a) seq FROM generate_series(1,25000)a WHERE NOT EXISTS(SELECT 1 FROM follows WHERE author=a) LIMIT 5000)
 INSERT INTO videos SELECT 127351700117730000+i, a, 1700000000250000+i/4, true
 FROM generate_series(1,100000)i JOIN outsiders ON seq=1+(i%5000)`)
		sql("VACUUM ANALYZE videos")
	default:
		panic(m)
	}
}
