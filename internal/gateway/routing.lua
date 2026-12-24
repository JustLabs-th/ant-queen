-- KEYS: deployment health, provider slots, group retry budget, attempt lease
-- ARGV: operation, provider limit, attempt ID, lease ms, retry rate (0 for first)
local health, slots, budget, lease = KEYS[1], KEYS[2], KEYS[3], KEYS[4]
local op, limit, id = ARGV[1], tonumber(ARGV[2]), ARGV[3]
local clock = redis.call('TIME')
local now = tonumber(clock[1])*1000 + math.floor(tonumber(clock[2])/1000)
local function field(k, name)
  return tonumber(redis.call('HGET', k, name) or '0')
end

if op == 'finish' then
  local generation = redis.call('GET', lease)
  if not generation then return 'ignored' end
  redis.call('DEL', lease)
  redis.call('ZREM', slots, id)
  if generation ~= redis.call('HGET', health, 'generation') then return 'ignored' end
  local probing = redis.call('HGET', health, 'probe') == id
  if probing then redis.call('HDEL', health, 'probe', 'probe_end') end
  if ARGV[4] == 'healthy' then
    redis.call('HDEL', health, 'failures', 'resume')
    if probing then return 'recovered' end
  elseif ARGV[4] == 'unhealthy' then
    local failures = redis.call('HINCRBY', health, 'failures', 1)
    local delay = tonumber(ARGV[5])
    if probing or failures >= tonumber(ARGV[6]) or delay > 0 then
      if delay <= 0 then delay = tonumber(ARGV[7]) end
      redis.call('HSET', health, 'generation', 'open:'..id, 'resume', now+delay, 'failures', 0)
      return 'opened'
    end
  end
  return 'done'
end

-- A retried Redis command must never spend twice.
if op == 'claim' and redis.call('EXISTS',lease) == 1 then return {0,0} end
local resume = field(health,'resume')
local probing = field(health,'probe_end') > now
if probing then return {1,1000} end
if resume > now then return {1,resume-now} end
if limit > 0 then
  redis.call('ZREMRANGEBYSCORE',slots,'-inf',now)
  if redis.call('ZCARD',slots) >= limit then return {2,0} end
end
if op == 'check' then return {0,0} end

local ttl, rate = tonumber(ARGV[4]), tonumber(ARGV[5])
if rate > 0 then
  -- Integer credits: each attempt costs 60000, each ms adds rate.
  local last = field(budget,'last')
  local credits = rate*60000
  if last > 0 then
    credits = math.min(credits,field(budget,'credits') + math.max(0,now-last)*rate)
  end
  if credits < 60000 then return {3,0} end
  redis.call('HSET',budget,'credits',credits-60000,'last',now)
  redis.call('PEXPIRE',budget,120000)
end
if limit > 0 then
  redis.call('ZADD',slots,now+ttl,id)
  if redis.call('PTTL',slots) < ttl then redis.call('PEXPIRE',slots,ttl) end
end
local generation = redis.call('HGET',health,'generation') or id
if resume > 0 then
  generation = 'probe:'..id
  redis.call('HSET',health,'probe',id,'probe_end',now+ttl)
end
redis.call('HSET',health,'generation',generation)
if redis.call('PTTL',health) < ttl+900000 then redis.call('PEXPIRE',health,ttl+900000) end
redis.call('SET',lease,generation,'PX',ttl)
return {0,resume > 0 and 1 or 0}
