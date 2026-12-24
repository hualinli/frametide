
if now>=tonumber(ARGV[11]) then return -1 end
local expected={'stream','string','hash','zset','string','hash','string'}
for i,k in ipairs(KEYS) do
 local kind=redis.call('TYPE',k).ok
 if kind~='none' and kind~=expected[i] then return -3 end
end
if (redis.call('GET',KEYS[5]) or '0-0')~=ARGV[1] then return -1 end
local old=redis.call('HGET',KEYS[6],ARGV[8])
if old then
 if old~=ARGV[9] then return -2 end
 return 0
end
-- Read pre-M10 records until their original deadline, without extending it.
local legacy=redis.call('GET',KEYS[7])
if legacy then
 if legacy~=ARGV[3]..':'..ARGV[4] then return -2 end
 return 0
end
local function remember()
 redis.call('HSETEX',KEYS[6],'EX',600,'FIELDS',1,ARGV[8],ARGV[9])
end
if ARGV[4]==ARGV[5] then
 remember()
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
 redis.call('ZREMRANGEBYRANK',KEYS[4],0,-tonumber(ARGV[10])-1)
 redis.call('EXPIRE',KEYS[4],604800)
else redis.call('ZREM',KEYS[4],ARGV[3]) end
redis.call('SET',KEYS[5],id,'EX',60)
remember()
return 1