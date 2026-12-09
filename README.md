# Ant Queen · LLM Gateway

Self-hosted LLM gateway ด้วย Go (`net/http` + chi) พร้อม Next.js Admin UI, PostgreSQL, Redis และ encrypted request/response capture

## Phase 1

- OpenAI-compatible `/v1/chat/completions` และ `/v1/models`
- OpenAI / Anthropic adapters: text, JSON responses, SSE และ function tool calls
- Providers (OpenAI-compatible / Anthropic) เพิ่มผ่าน Admin UI ได้ทันที พร้อม preset ของ provider ยอดนิยมและ local servers; API key เก็บแบบเข้ารหัส
- Model aliases ที่แก้ไขผ่าน Admin UI/API และบันทึกใน PostgreSQL
- API keys แบบ hash: สร้าง, หมุน, revoke, model allowlist, RPM, concurrency และ monthly budget
- **SSO optional**: `auth.mode: disabled` เข้า Admin ได้ทันที; `oidc` ใช้ SSO พร้อม session และ role
- Admin / Viewer และ permission อ่าน payload แยกต่างหาก
- บันทึก client/upstream requests, responses และ SSE events ก่อนส่งต่อ เข้ารหัสเป็นค่าเริ่มต้น และ Owner ปิดได้ในหน้า Settings
- ค้นหา request history ตาม model, key, owner, state และช่วงเวลา พร้อม Live/Pause
- Request Inspector: Conversation, Raw JSON, Tools, Attempts และ Timing waterfall
- Playground: ทดลอง JSON/SSE, ปรับ model/parameters, Copy cURL และเปิด request ย้อนหลัง
- Overview: traffic/errors/P95 latency/spend ช่วง 24h/7d/30d พร้อม breakdown ตาม model/key
- Worker สำหรับ archive, retention และกู้สถานะคำขอที่ process หยุดกลางทาง
- Audit trail, health/readiness, Prometheus metrics และ optional OTLP traces

อ่าน [ขอบเขต API](docs/compatibility.md) และ [ข้อรับประกันการบันทึก/งบประมาณ](docs/architecture.md) ก่อนใช้งานจริง

## เริ่มด้วย Docker Compose

ต้องมี Docker Engine/Compose, OpenSSL และ Python 3 สำหรับ setup script

```sh
./scripts/setup-local.sh
docker compose --env-file .env -f deploy/compose.yaml up --build
```

เปิด [Admin UI](http://localhost:8080/admin) ได้ทันทีโดยไม่ต้อง login ค่าเริ่มต้น bind port ไว้ที่ loopback และ SSO ปิดอยู่

ในโหมดที่ไม่มี SSO (`auth.mode: disabled`) gateway ตรวจ `Host` ของ request ไปที่ `/admin`, `/auth` และ `/metrics` เพื่อกัน DNS rebinding (เว็บอื่นที่เปิดอยู่ในเบราว์เซอร์ของคุณใช้ชื่อโดเมนที่ชี้มาที่เครื่องนี้เพื่ออ่านประวัติ prompt) จึงต้องเปิด Admin UI ผ่านที่อยู่เดียวกับ `public_url` (ถ้า `public_url` เป็น loopback ใช้ `localhost`, `127.0.0.1` และ `[::1]` พอร์ตเดียวกันได้) ถ้าเปิดผ่านที่อยู่อื่น เช่น IP ในแลน จะได้ 403 ให้ตั้ง `public_url` ให้ตรงกับที่ใช้ ส่วน `/v1` และ `/healthz` ไม่ถูกตรวจ โหมดนี้ยังหมายความว่า **ใครที่เข้าถึงพอร์ตได้ก็เป็น Owner** อย่า bind นอก loopback โดยไม่มี reverse proxy ที่ยืนยันตัวตนหรือเปิด SSO ในโหมดนี้ gateway จะไม่ยอม start ถ้า `listen` หรือ `public_url` ไม่ใช่ loopback เว้นแต่ตั้ง `auth.insecure_allow_remote: true` ซึ่งใช้กับ container ตอนพัฒนาเท่านั้น (`deploy/compose.yaml` ตั้งไว้ และ publish พอร์ตแค่ 127.0.0.1)

1. ในหน้า **Providers** กด Add provider แล้วเลือก preset (หรือ Custom) ใส่ชื่อ, base URL และ API key ไม่ต้อง restart
2. ในหน้า **Models** สร้าง alias ที่ชี้ไป provider นั้นด้วย model ID ที่บัญชีของคุณเข้าถึงได้ และตั้งราคา USD / million tokens
3. ในหน้า API keys สร้าง key พร้อม model allowlist, RPM, concurrency และ budget
4. เก็บ credential ที่แสดงครั้งเดียว แล้วนำไปใช้กับ client ของคุณ

ค่า budget `0` หมายถึงไม่จำกัดวงเงิน; keys ที่มี budget ต้องใช้ model ที่ตั้งราคาแล้ว

### Providers

Provider มาได้จาก 2 ที่:

- **Admin UI** (แนะนำ): เพิ่ม แก้ และลบได้เฉพาะ **Owner** (Admin และ Viewer เห็นรายการแต่แก้ไม่ได้) API key ถูกเข้ารหัสด้วย AES-256-GCM ด้วย `GATEWAY_ENCRYPTION_KEY` ก่อนเก็บใน PostgreSQL และไม่ถูกส่งกลับไปที่ UI อีก เมื่อแก้ provider เดิมโดยเว้นช่อง API key ว่าง key เดิมจะถูกเก็บไว้ ลบ provider ที่ model alias ยังใช้อยู่ไม่ได้
- **Config ของ operator** (`providers:` ใน YAML, key จาก `.env`): ใช้เมื่ออยากให้ credentials อยู่นอกฐานข้อมูล ถ้าชื่อซ้ำกับ provider ใน UI ค่าจาก config จะชนะ และในหน้า Providers จะแสดงเป็น `config` ซึ่งแก้จาก UI ไม่ได้

ชื่อ provider ใช้ตัวอักษร, ตัวเลข, `.`, `-` และ `_` ได้ไม่เกิน 64 ตัว ส่วน local servers (Ollama, vLLM, LM Studio, llama.cpp) ใน preset ชี้ไปที่ `host.docker.internal` เพราะ gateway รันใน container ถ้า endpoint ไม่ต้องใช้ auth ให้ใส่ API key เป็นค่าใดก็ได้ เช่น `none`
ถ้า provider อยู่ในเครือข่ายภายในที่ใช้ชื่อโฮสต์หรือ CA ขององค์กร ต้องเพิ่ม `extra_hosts` และ mount CA ให้ container ของ gateway (ดูตัวอย่างใน `deploy/compose.local.yaml`)

```sh
# ตั้ง GATEWAY_API_KEY ผ่าน shell/session ของคุณก่อน
curl http://localhost:8080/v1/chat/completions \
  -H "Authorization: Bearer $GATEWAY_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"model":"chat-fast","messages":[{"role":"user","content":"สวัสดี"}],"max_tokens":256}'
```

ดู `.env.example` และ `configs/example.yaml` สำหรับค่าทั้งหมด Compose ใช้ `configs/example.yaml`; การรันด้วย Go โดยตรงใช้ `configs/local.yaml`
Model config ใน YAML seed เฉพาะ aliases ที่ยังไม่มี การแก้ aliases ที่มีอยู่ให้ใช้ Admin UI/API
`providers:` และ `models:` ใน YAML ว่างได้ (`{}`) เมื่อจัดการทั้งหมดผ่าน Admin UI

## รันด้วย Go / Node โดยตรง

ต้องมี Go 1.26.10+, Node 24+, pnpm 11.25.0, PostgreSQL และ Redis ที่รันอยู่

```sh
./scripts/setup-local.sh
# แก้ DATABASE_URL / REDIS_URL ใน .env ให้ตรงกับระบบ local
set -a
. ./.env
set +a
make migrate
make run
```

เปิด terminal เพิ่มสำหรับ worker และ UI โดยโหลด `.env` แบบเดียวกัน:

```sh
make worker
# อีก terminal
cd web
pnpm install --frozen-lockfile
pnpm dev
```

เข้า UI ผ่าน gateway ที่ `http://localhost:8080/admin` เพื่อให้ UI และ API อยู่ origin เดียวกัน

หากเปลี่ยน origin ให้แก้ `public_url` หรือ `GATEWAY_PUBLIC_URL` ด้วย ส่วน `GATEWAY_LISTEN` และ `GATEWAY_WEB_URL` ใช้ override สำหรับ container ได้

## เปิด SSO เมื่อต้องการ

ใน config ที่ใช้งาน:

```yaml
auth:
  mode: oidc
  issuer: "${OIDC_ISSUER}"
  client_id: "${OIDC_CLIENT_ID}"
  client_secret: "${OIDC_CLIENT_SECRET}"
  admin_subjects: ["subject-from-your-idp"]
  payload_subjects: []
```

ตั้ง redirect URI ใน IdP เป็น `<public_url>/auth/callback` แล้ว restart gateway
ผู้ใช้ที่เข้าครั้งแรกจะเป็น Viewer ยกเว้น subject ที่อยู่ใน `admin_subjects` ซึ่งจะได้สิทธิ์ Admin และอ่าน payload ได้ สิทธิ์ที่ config ให้ยังตามค่า config ต่อไปตราบที่ไม่มีใครแก้ด้วยมือ: ลบ subject ออกจาก `admin_subjects` หรือ `owner_subjects` แล้วสิทธิ์นั้นจะถูกถอนเมื่อคนนั้นเข้าสู่ระบบครั้งถัดไป (หรือเรียกด้วย bearer token) และเพิ่ม subject เข้าไปก็จะยกสิทธิ์ให้ ส่วนสิทธิ์ที่ Owner แก้ในหน้า Users จะไม่ถูก config เขียนทับ เว้นแต่ตั้ง `*_groups` ซึ่งทำให้ IdP เป็นผู้กำหนดสิทธิ์ทุกครั้งที่ login (ดูหมายเหตุใน [docs/keycloak.md](docs/keycloak.md))

โหมด `disabled` ใช้ actor `anonymous` ที่มีสิทธิ์ Admin และอ่าน payload ได้ ไม่ต้องสร้าง user/session ส่วน `/v1/*` รับ gateway API key เสมอ และเมื่อเปิด `oidc` ยังรับ access token จาก IdP ได้ด้วย ตาม policy ของ group (ดู [Keycloak setup](docs/keycloak.md))

OIDC ใช้ authorization code + PKCE + state + nonce, session อายุ 8 ชั่วโมง และ HttpOnly/SameSite cookie (Secure เมื่อ public URL เป็น HTTPS) Logout ลบ local session; ไม่ได้ logout จาก IdP ทั้งองค์กร

## Request capture และ storage

- PostgreSQL เป็น durable journal ของ capture events
- **การเข้ารหัสบทสนทนา** (หน้า **Settings**, เปิดเป็นค่าเริ่มต้น): เมื่อเปิด prompt, คำตอบ และ tool traffic ถูกเข้ารหัส AES-256-GCM ด้วย `GATEWAY_ENCRYPTION_KEY` ก่อนเขียนลง database และ archive เมื่อปิด จะเก็บเป็นข้อความธรรมดา ใครที่อ่าน database, ไฟล์ archive หรือ backup ได้ก็อ่านบทสนทนาได้โดยไม่ต้องมีกุญแจและไม่มีบันทึกใน audit
  - เปลี่ยนได้เฉพาะ **Owner** (Admin ดูค่าได้) และทุกการเปลี่ยนถูกบันทึกใน Audit log (`settings.capture_encryption_on` / `_off`)
  - มีผลกับ request ที่เริ่มหลังการเปลี่ยน แต่ละ request จำโหมดของตัวเอง (`encrypted` ใน metadata) บทสนทนาที่เก็บไปแล้วจึงยังเปิดอ่านได้เสมอ และไม่ถูกเข้ารหัสหรือถอดรหัสย้อนหลัง
  - ไฟล์ archive ที่เข้ารหัสชื่อ `<id>.json.enc` ส่วนที่ไม่เข้ารหัสชื่อ `<id>.json`
  - API key ของ provider และ login state ของ SSO เข้ารหัสเสมอ ไม่ขึ้นกับค่านี้ จึงยังต้องตั้ง `GATEWAY_ENCRYPTION_KEY` ทุกกรณี
- Worker ย้าย events ไป filesystem archive (local/Compose) หรือ S3-compatible storage
- S3 bucket ต้องสร้างไว้ก่อน ตั้ง `capture.storage: s3`, `endpoint` เป็น host[:port] ไม่มี scheme และเลือก `secure` ให้ตรงกับ endpoint
- Gateway และ worker ต้องใช้ encryption key เดียวกันและเข้าถึง archive ชุดเดียวกัน
- เก็บ `GATEWAY_ENCRYPTION_KEY` ไว้อย่างถาวรและสำรองพร้อม database/archive; การเปลี่ยนค่านี้ไม่ได้ re-encrypt logs เดิม
- Retention เริ่มต้น 30 วัน (`capture.retention_days`) Owner ตั้งค่าใหม่ได้ในหน้า **Settings** (1–3650 วัน หรือเว้นว่างเพื่อใช้ค่าใน config) วันหมดอายุถูกกำหนดตอน request เริ่ม การเปลี่ยนจึงมีผลกับ request ใหม่เท่านั้น เมื่อหมดอายุจะลบ request metadata, attempts, payload และ ledger ของ request นั้น; monthly budget aggregates ยังคงอยู่ Audit trail แยกจาก retention นี้
- ไม่บันทึก Authorization, cookies หรือ provider API keys ใน capture metadata แต่ prompt/response อาจมีข้อมูลที่ผู้ใช้ส่งมาเองตามข้อกำหนด full capture

## ตรวจสอบ

```sh
go test -race ./...
go vet ./...
cd web && pnpm test:unit && pnpm typecheck && pnpm build
```

Integration tests ต้องใช้ฐานข้อมูลสำหรับทดสอบโดยเฉพาะ แต่ละ fixture สร้างและลบ schema ของตัวเอง ใช้ Redis-compatible miniredis และ HTTP/OIDC/S3 simulators โดยไม่มีการเรียก LLM จริง

```sh
TEST_DATABASE_URL='postgres://gateway:gateway@localhost:5432/gateway_test?sslmode=disable' \
  go test -race ./...
```

Browser tests ครอบคลุม Admin → keys → inference → payload, Playground → Inspector → replay → Overview และ tool calls:

```sh
cd web
pnpm exec playwright install chromium
TEST_DATABASE_URL='postgres://gateway:gateway@localhost:5432/gateway_test?sslmode=disable' pnpm test:e2e
```

Browser fixture ใช้ port 18080 และ Next ใช้ 13000 หากมี Chromium อยู่แล้วตั้ง `PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH` ได้

Generate database queries หลังแก้ SQL:

```sh
go run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1 generate
```

## Observability

`/healthz` ตรวจ process, `/readyz` ตรวจ PostgreSQL/Redis และ `/metrics` ใช้ Admin authorization ตาม auth mode
ตั้ง `OTEL_EXPORTER_OTLP_ENDPOINT` เพื่อเปิด HTTP OTLP trace export; ไม่ตั้งค่านี้ tracing จะปิด ข้อมูล prompt/response ไม่ถูกใส่ใน traces

ดู [architecture](docs/architecture.md), [API compatibility](docs/compatibility.md), [OpenAPI](api/openapi.yaml) และ [verification](docs/verification.md)

## ใช้งาน Admin UI

- เมนูแบ่งเป็น 3 กลุ่ม: **Traffic** (Overview, Requests, Playground), **Access** (API keys, Policies, People, Audit log สำหรับ admin) และ **Setup** (Providers, Models)
- หน้า, ตัวกรอง และ request ที่เปิดอยู่เก็บไว้ใน URL จึงแชร์ลิงก์, bookmark และกด Back ได้ เช่น `/admin?view=requests&request=<id>&tab=timing`
- **Overview** ตัวเลขสรุปแต่ละตัวเป็นปุ่มเลือกกราฟ มีส่วน Needs attention ที่ชี้ model/key ที่มี error พร้อมลิงก์ไปดู request ที่กรองแล้ว กราฟใช้ inference requests เท่านั้น ไม่นับ `/v1/models`
- **Requests** อัปเดตทุก 3 วินาทีเมื่อเปิด Live updates แต่ละแถวมี timeline แสดงช่วงรอ output แรก ช่วง output และจุดที่จบด้วย error เปิด request แล้ว Inspector จะอยู่ข้างรายการ (เต็มจอบนมือถือ) การโหลดเนื้อหายังตรวจ payload permission และบันทึก audit ทุกครั้ง
- **Inspector** อ่านบทสนทนา, attempts, timing, function arguments/results และ JSON/events ได้ ใช้ Open in Playground เพื่อนำ request มาเป็น draft โดยไม่ส่งซ้ำทันที
- **Playground** ใส่ gateway API key ที่มีสิทธิ์ใช้ alias (เก็บเฉพาะในหน้านี้), ปรับ system/user message และ parameters แล้วกด Run request รองรับ Stop generation และ Continue conversation; tool calls แสดงผลให้ตรวจสอบ ไม่ได้ execute tools อัตโนมัติ
- cURL command ใช้ `$GATEWAY_API_KEY` แทน credential จริง ส่วน JSON ขั้นสูงต้องกด Apply JSON ก่อน Run
- **Settings** (Admin ดูได้, Owner แก้ได้) ตั้งค่าทั้ง gateway โดยไม่ต้อง restart ทุกการเปลี่ยนถูกบันทึกใน Audit log
  - **Conversation logs:** การเข้ารหัสบทสนทนา (การปิดต้องยืนยันใน dialog) และจำนวนวันที่เก็บ (ดู [Request capture และ storage](#request-capture-และ-storage))
  - **Roles:** บอกว่า group ใน SSO ได้อะไร: role หนึ่งประกอบด้วย Tool set (agent ทำอะไรแทนคนนั้นได้), Policy (ใช้ model ไหน เท่าไร) และสิทธิ์เข้า console (ไม่มี / Viewer / Admin / Owner กับสิทธิ์อ่านบทสนทนา) แล้ว map group ไปที่ role หรือให้ role รายคนในหน้า People คนที่ไม่มี role เลยเข้า console หรือใช้ tool ไม่ได้ (เลือก default role ได้ถ้าต้องการให้ทุกคนได้) รายชื่อ group ใน config (`owner_groups` ฯลฯ) ยังใช้ได้เสมอเป็นทางสำรอง ดู [docs/worker-roles.md](docs/worker-roles.md)
  - **Tool sets:** ชุดสิทธิ์ของ agent (tools, rules, folders, network, skills, mode, limits) สร้างครั้งเดียวแล้วให้หลาย role ใช้ร่วมกัน
  - **Ant Code:** ค่าที่แอป Ant Code ดึงจาก `GET /v1/client-config` ตอนล็อกอินและทุกครั้งที่หน้าต่างกลับมา focus ได้แก่ model เริ่มต้น, permission mode เริ่มต้นและ mode ที่ปล่อยมากที่สุดที่อนุญาต (`plan` < `default` < `accept-edits` < `auto`), จำนวน step สูงสุดต่อรอบ, deny rules ของทั้งบริษัท (เช่น `read(**/.env)`, `shell(curl *)`), คำสั่งของบริษัทที่ต่อท้าย system prompt และข้อความแจ้งเรื่องการบันทึกที่แสดงในหน้าบัญชีของแอปหลังล็อกอิน (ถ้าเว้นว่าง แอปจะบอกจำนวนวันที่เก็บและการเข้ารหัสเอง) ค่าว่างหมายถึงใช้ค่าเริ่มต้นของแอป แอปเป็นผู้บังคับใช้ค่าเหล่านี้เอง จึงเป็นนโยบายสำหรับผู้ใช้แอปของบริษัท ไม่ใช่กำแพงความปลอดภัย ส่วน model, rate limit, งบ และ log บังคับที่ gateway
- **Models** แต่ละ alias มีส่วน "For Ant Code" ระบุว่ารับรูปภาพ/PDF ได้ไหม, รองรับ thinking ไหม, thinking budget และ max output เริ่มต้น ค่าเหล่านี้ส่งไปกับ `/v1/models` เว้นว่างไว้เพื่อให้แอปตัดสินใจเอง
  - ค่าที่ยังอยู่ใน config เท่านั้น: การเชื่อมต่อ (URL, database, Redis, encryption key), การตั้งค่า SSO (`issuer`, `client_id`, `groups_claim`, `service_audience`), storage ของ archive และ timeout/retry
- **Providers** แสดง provider ทั้งจาก UI และ config พร้อมสถานะว่ามี API key แล้วหรือยัง Owner เพิ่มจาก preset หรือ Custom ได้ (ดู [Providers](#providers))
- **Policies** กำหนด models, rate limit และงบ ที่ role ให้กับคน (role ระบุชื่อ policy ใน Settings → Roles) หรือที่ `client:<client id>` ได้สำหรับ service client ถ้าไม่มี policy ที่ตรง token จะถูกปฏิเสธ
- Rotate, Revoke, ลบ policy และลบ provider ต้องยืนยันใน dialog ที่บอกผลกระทบก่อนทุกครั้ง
- ธีมตามระบบ (สว่าง/มืด) หรือเลือกเองได้ที่ตัวเลือกธีมบนแถบด้านบน ฟอนต์ถูกดาวน์โหลดตอน build และเสิร์ฟจาก console เอง ไม่มี request ไป Google ตอนใช้งาน
- เมื่ออัปเกรด ให้รัน migration ก่อนเริ่ม backend เพื่อเพิ่ม `operation` และ `first_output_at` ข้อมูล timing เดิมที่ไม่มีการวัดจะแสดงเป็น “—”
