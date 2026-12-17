#!/usr/bin/env bash
set +x
set -euo pipefail

base=${BASE_URL:-http://127.0.0.1:8080}
api="${base%/}/api/v1"
random_hex() { od -An -N "$1" -tx1 /dev/urandom | tr -d ' \n'; }
suffix=$(random_hex 6)
first="a$suffix"
taken="b$suffix"
renamed="帧潮_$suffix"
password="Ft!7$(random_hex 12)"

fail() { printf '失败，%s\n' "$1" >&2; exit 1; }
credentials() { printf '{"username":"%s","password":"%s"}' "$1" "${2:-$password}"; }
name_only() { printf '{"username":"%s"}' "$1"; }
field() { printf '%s' "$body" | jq -er "$@" 2>/dev/null || fail '响应字段不符合预期'; }

request() {
  local label=$1 method=$2 path=$3 expected=$4 data=${5:-} bearer=${6:-} reply status
  # 通过标准输入传递请求体和会话令牌，避免把凭据放进 curl 的命令行。
  reply=$({
    if [[ -n $data ]]; then printf 'data = %s\n' "$(printf '%s' "$data" | jq -Rs .)"; fi
    if [[ -n $bearer ]]; then printf 'header = "Authorization: Bearer %s"\n' "$bearer"; fi
  } | curl -q -sS --max-time 15 -X "$method" -H 'Content-Type: application/json' \
      --config - -w '%{http_code}' "$api$path") || fail "$label 请求失败"
  status=${reply: -3}
  body=${reply%???}
  printf '%s  HTTP %s\n' "$label" "$status"
  [[ $status == "$expected" ]] || fail "预期 HTTP $expected"
  field 'keys == ["code","data","message"] and (.message | type == "string" and length > 0) and
    all(.. | objects; (has("password_hash") or has("password") or has("PasswordHash")) | not)' >/dev/null
  if [[ $status == 2* ]]; then
    field '.code == 0 and .message == "success"' >/dev/null
  else
    field --argjson expectedCode "${7:?expected error code}" '.data == null and .code == $expectedCode' >/dev/null
  fi
}

check_user() {
  field --arg id "$user_id" --arg name "$1" \
    '.data.user.id == $id and .data.user.username == $name' >/dev/null
}

login() {
  request "$2" POST /auth/login 200 "$(credentials "$1")"
  check_user "$1"
  token=$(field 'select(.data.token_type == "Bearer") | .data.token | strings | select(test("^[A-Za-z0-9_-]+$"))')
}

logout() {
  request 登出 POST /auth/logout 200 '' "$token"
  field '.data == null' >/dev/null
  request 已撤销会话 GET /users/me 401 '' "$token" 11006
}

request 非法注册参数 POST /auth/register 400 '{}' '' 11001
request 注册 POST /auth/register 201 "$(credentials "$first")"
user_id=$(field '.data.user.id | strings | select(test("^[1-9][0-9]*$"))')
check_user "$first"
request 重复注册 POST /auth/register 409 "$(credentials "$first")" '' 11003
request 大小写冲突 POST /auth/register 409 "$(credentials "A$suffix")" '' 11003
request 注册第二个账号 POST /auth/register 201 "$(credentials "$taken")"
request 未登录读取 GET /users/me 401 '' '' 11006
request 未登录改名 PATCH /users/me/username 401 "$(name_only "$renamed")" '' 11006
request 错误密码 POST /auth/login 401 "$(credentials "$first" "${password}x")" '' 11005
login "$first" 登录
request 查询本人 GET /users/me 200 '' "$token"
check_user "$first"
request 改名冲突 PATCH /users/me/username 409 "$(name_only "$taken")" "$token" 11003
request 改名 PATCH /users/me/username 200 "$(name_only "$renamed")" "$token"
check_user "$renamed"
request 改名后查询 GET /users/me 200 '' "$token"
check_user "$renamed"
request 旧用户名登录 POST /auth/login 401 "$(credentials "$first")" '' 11005
logout
login "$renamed" 新用户名登录
logout

# 两次并发注册同一用户名，数据库中只能有一个成功的写入。
race_register() {
  credentials "race_$suffix" | curl -q -sS --max-time 15 -o /dev/null \
    -H 'Content-Type: application/json' --data-binary @- -w '%{http_code}\n' "$api/auth/register"
}
codes=$( { race_register & race_register & wait; } | sort )
[[ $codes == $'201\n409' ]] || fail "并发注册返回 $codes"
printf '并发注册  HTTP 201 + 409\n'
printf '认证冒烟测试通过\n'
