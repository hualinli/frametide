package main

// Input is a known, warm state. Pending overrides the recent positives,
// including explicit zero tombstones. Production needs a cold miss path.
const overlay = `
if redis.call('EXISTS',KEYS[5])==1 then return -1 end
local pending=redis.call('HGET',KEYS[2],ARGV[3])
local before
if pending then before=string.sub(pending,1,1)
else before=redis.call('ZSCORE',KEYS[1],ARGV[3]) and '1' or '0' end
local n=0
if before~=ARGV[4] then
 local id=redis.call('XADD',KEYS[4],'*','user',ARGV[2],'video',ARGV[3],'liked',ARGV[4],'op',ARGV[6],'time',ARGV[5])
 redis.call('HSET',KEYS[2],ARGV[3],ARGV[4]..':'..id)
 if ARGV[4]=='1' then redis.call('ZADD',KEYS[1],ARGV[5],ARGV[3])
 else redis.call('ZREM',KEYS[1],ARGV[3]) end
 n=1
end
redis.call('SET',KEYS[5],1,'EX',600)
return n
`
