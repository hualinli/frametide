
local expected={'stream','string','hash','zset','string','string'}
for i,k in ipairs(KEYS) do
 local kind=redis.call('TYPE',k).ok
 if kind~='none' and kind~=expected[i] then return -3 end
end
if (redis.call('GET',KEYS[5]) or '0-0')~=ARGV[1] then return -1 end
local fingerprint=ARGV[3]..':'..ARGV[4]
local old=redis.call('GET',KEYS[6])
if old then
 if old~=fingerprint then return -2 end
 return 0
end
if ARGV[4]==ARGV[5] then
 redis.call('SET',KEYS[6],fingerprint,'EX',600)
 return 0
end
local prev=redis.call('GET',KEYS[2])
if not prev or redis.call('XLEN',KEYS[1])>=100000 or
 (redis.call('HLEN',KEYS[3])>=2048 and redis.call('HEXISTS',KEYS[3],ARGV[3])==0) then return -3 end
local id=redis.call('XADD',KEYS[1],'*','prev',prev,'actor',ARGV[2],ARGV[7],ARGV[3],'on',ARGV[4],'at',ARGV[6])
redis.call('SET',KEYS[2],id)
redis.call('HSET',KEYS[3],ARGV[3],ARGV[4]..':'..id..':'..ARGV[6])
if ARGV[4]=='1' then
 redis.call('ZADD',KEYS[4],ARGV[6],ARGV[3])
 redis.call('ZREMRANGEBYRANK',KEYS[4],0,-1001)
 redis.call('EXPIRE',KEYS[4],604800)
else redis.call('ZREM',KEYS[4],ARGV[3]) end
redis.call('SET',KEYS[5],id,'EX',86400)
redis.call('SET',KEYS[6],fingerprint,'EX',600)
return 1