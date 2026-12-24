# Ant Queen · LLM Gateway

Ant Queen คือ **gateway กลางสำหรับเรียก LLM** ที่องค์กรรันเองได้ (self-hosted) เขียนด้วย Go พร้อมหน้าจัดการ (Admin UI) ด้วย Next.js, PostgreSQL, Redis และการบันทึกบทสนทนาแบบเข้ารหัส

แอปและเครื่องมือของคุณเรียกโมเดลผ่าน endpoint แบบ OpenAI เพียงที่เดียว ส่วนเรื่องที่ต้องคุมรวมศูนย์ ได้แก่ ใครเรียกได้ เรียกโมเดลไหน เร็วแค่ไหน ใช้งบเท่าไร และเก็บบทสนทนาอย่างไร Queen จัดการให้ทั้งหมดโดยไม่ต้องแก้โค้ดของแอป

![Overview: ปริมาณคำขอ, error, ความหน่วง P95 และค่าใช้จ่ายโดยประมาณ](docs/images/overview.png)

> **เรื่องภาพในเอกสารนี้:** ทุกภาพจับจากระบบทดลองที่รันแยกต่างหาก ใช้ mock LLM (`deploy/mock-llm`) และข้อมูลตัวอย่าง ไม่ใช่ข้อมูลจริงของใคร หน้า Infrastructure จึงแสดงสถานะเริ่มต้น เพราะไม่มีเครื่อง GPU ให้เฝ้า

## สารบัญ

- [Ant Queen ทำอะไร](#ant-queen-ทำอะไร)
- [ภาพรวมสถาปัตยกรรม](#ภาพรวมสถาปัตยกรรม)
- [เริ่มด้วย Docker Compose](#เริ่มด้วย-docker-compose)
- [ตั้งค่า provider, model และ API key (ครั้งแรก)](#ตั้งค่า-provider-model-และ-api-key-ครั้งแรก)
- [เรียกใช้จาก client](#เรียกใช้จาก-client)
- [ทัวร์ Admin UI](#ทัวร์-admin-ui)
- [ผู้ใช้ สิทธิ์ และ SSO](#ผู้ใช้-สิทธิ์-และ-sso)
- [บันทึกบทสนทนาและที่เก็บข้อมูล](#บันทึกบทสนทนาและที่เก็บข้อมูล)
- [Infrastructure: เฝ้า GPU และจัดการ replica](#infrastructure-เฝ้า-gpu-และจัดการ-replica)
- [Workers และ Jobs (สำหรับ ant-drones)](#workers-และ-jobs-สำหรับ-ant-drones)
- [Connectors และเครื่องมืออีเมล](#connectors-และเครื่องมืออีเมล)
- [การตั้งค่า](#การตั้งค่า)
- [ติดตั้งบนเซิร์ฟเวอร์จริง](#ติดตั้งบนเซิร์ฟเวอร์จริง)
- [รันด้วย Go / Node โดยตรง](#รันด้วย-go--node-โดยตรง)
- [Observability](#observability)
- [พัฒนาและทดสอบ](#พัฒนาและทดสอบ)
- [แก้ปัญหาที่พบบ่อย](#แก้ปัญหาที่พบบ่อย)
- [เอกสารเพิ่มเติม](#เอกสารเพิ่มเติม)

## Ant Queen ทำอะไร

ศัพท์ในระบบนี้: **ant-queen** คือ gateway ตัวนี้, **ant-drones** คือแอป GUI ที่คนใช้, **ant-worker** คือ Codex ที่รันบนเครื่อง edge

**สำหรับคนที่เรียกโมเดล**

- เรียก `/v1/chat/completions` และ `/v1/models` แบบ OpenAI ได้ทันที รองรับข้อความ, JSON mode, SSE streaming, function tool calls และรูปภาพแบบ data URL
- มี `/v1/responses` (Responses API) ให้ Codex ใช้ เพราะ Codex รองรับเฉพาะ API นี้ ดู [docs/responses-api.md](docs/responses-api.md)
- ส่วนต่อของ provider มี 2 แบบ: OpenAI-compatible (OpenAI, vLLM, Ollama, LM Studio, llama.cpp ฯลฯ) และ Anthropic ผู้เรียกใช้ชื่อ **alias** เช่น `chat-fast` โดยไม่ต้องรู้ว่าอยู่หลังบ้านเป็นของใคร

**สำหรับคนดูแลระบบ**

- **API key** เก็บแบบ hash: สร้าง, หมุน (rotate), ยกเลิก, จำกัดโมเดลที่ใช้ได้, RPM, จำนวนคำขอพร้อมกัน และงบรายเดือน
- **SSO (OIDC) เป็นทางเลือก**: ปิดไว้ก็เข้า Admin ได้ทันทีสำหรับงานพัฒนา เปิดแล้วมี session, role (Owner / Admin / Viewer) และสิทธิ์อ่านบทสนทนาแยกต่างหาก
- **บันทึกทุกคำขอ** ทั้งฝั่ง client และ upstream พร้อม SSE events เข้ารหัสเป็นค่าเริ่มต้น และค้นย้อนหลังได้ตาม model, key, ผู้ใช้, สถานะ และช่วงเวลา
- **Overview** สรุป traffic, error, P95 latency และค่าใช้จ่ายโดยประมาณ ส่วน **Request Inspector** เปิดดูบทสนทนา, tool calls, ความพยายามส่งต่อแต่ละครั้ง (attempts) และ timing waterfall
- **Audit log**, `/healthz` `/readyz`, Prometheus metrics และ OTLP traces (ถ้าเปิด)
- **Infrastructure (ทางเลือก)**: เฝ้า GPU (CPU/RAM/GPU/อุณหภูมิ/พลังงาน) ผ่าน SSH, รวม replica ของโมเดลเป็น pool, deploy และ rollout แบบ canary, autoscaling, maintenance
- **Workers และ Jobs**: ให้ ant-drones คุยกับ ant-worker ที่เครื่อง edge ผ่าน Queen และตั้งงานตามเวลาหรือ webhook
- **Connectors (MCP)** และเครื่องมือส่งอีเมลที่ Queen คุมสิทธิ์เอง

อ่าน [ขอบเขต API](docs/compatibility.md) และ [ข้อรับประกันการบันทึก/งบประมาณ](docs/architecture.md) ก่อนใช้งานจริง

## ภาพรวมสถาปัตยกรรม

```mermaid
flowchart LR
  Client["แอป / SDK / Codex"] -->|"/v1/*  + API key"| Gateway
  Browser["เบราว์เซอร์ผู้ดูแล"] -->|"/admin"| Gateway
  subgraph Queen["Ant Queen"]
    Gateway["gateway (Go, chi)"] --> Web["web (Next.js Admin UI)"]
    Worker["worker (archive / retention / recovery)"]
  end
  Gateway --> PG[("PostgreSQL")]
  Gateway --> Redis[("Redis")]
  PG --> Worker
  Worker --> Archive[("ไฟล์ archive หรือ S3")]
  Gateway --> Providers["Providers: OpenAI-compatible / Anthropic / vLLM"]
  Gateway <-.->|"ถ้าเปิด SSO"| IdP["OIDC (เช่น Keycloak)"]
  Gateway -.->|"token ร่วม"| Collector["infrastructure collector (ทางเลือก)"]
  Collector -.->|"SSH, อ่านอย่างเดียว"| GPU["เครื่อง GPU"]
```

| ส่วน | หน้าที่ | พอร์ตเริ่มต้น |
|---|---|---|
| `cmd/gateway` | รับคำขอ `/v1/*`, Admin API, proxy หน้า UI, ตรวจสิทธิ์/โควตา/งบ แล้วส่งต่อ provider | 8080 |
| `cmd/worker` | ย้ายบทสนทนาไป archive, ลบตาม retention, กู้สถานะคำขอที่ process หยุดกลางทาง | ไม่เปิดพอร์ต |
| `cmd/migrate` | ย้าย schema ของ PostgreSQL (ต้องรันก่อนเริ่ม gateway เมื่ออัปเกรด) | ไม่มี |
| `cmd/infrastructure` | collector ทางเลือก: เฝ้า GPU ผ่าน SSH และดูแล replica pool | 4190 (loopback) |
| `web/` | Admin UI (Next.js) ผู้ใช้เข้าผ่าน gateway ที่ `/admin` เพื่อให้ UI และ API อยู่ origin เดียวกัน | 3000 |

PostgreSQL เป็นแหล่งความจริงของ credential, session, catalog, งบ, สถานะคำขอ, บทสนทนาที่เข้ารหัส และ audit ส่วน Redis ใช้ควบคุม RPM และจำนวนคำขอพร้อมกัน (ไม่ต้องมี message broker)

โครงสร้างโค้ดคร่าว ๆ:

| ที่ | เนื้อหา |
|---|---|
| `internal/gateway` | ลำดับของคำขอหนึ่งรายการ: ตรวจ key → นโยบาย → โควตา → บันทึก → ส่งต่อ → retry |
| `internal/provider` | ชนิดของคำขอ, การแปลง OpenAI ↔ Anthropic, การอ่าน SSE |
| `internal/identity` | OIDC, session, role และการกัน CSRF |
| `internal/quota` | ควบคุม RPM/concurrency ด้วย Lua ใน Redis |
| `internal/capture` | บันทึก/เข้ารหัส/ย้ายบทสนทนาไป archive |
| `internal/store` | SQL กับกฎของข้อมูล (นโยบาย, role, การรวมค่า) |
| `internal/infrastructure` | collector, fleet, routing, autoscaling, scheduling |
| `internal/link`, `internal/jobs` | เส้นทางของ ant-worker และงานตามเวลา |
| `internal/transport/http` | router และ Admin handlers |
| `db/migrations`, `db/queries` | migration และ query (generate ด้วย sqlc) |

## เริ่มด้วย Docker Compose

ต้องมี Docker Engine/Compose, OpenSSL และ Python 3 สำหรับ setup script

```sh
./scripts/setup-local.sh
docker compose --env-file .env -f deploy/compose.yaml up --build
```

`setup-local.sh` สร้าง `.env` ที่มีรหัสผ่านฐานข้อมูลและ `GATEWAY_ENCRYPTION_KEY` ให้ จากนั้นเปิด [Admin UI](http://localhost:8080/admin) ได้ทันทีโดยไม่ต้อง login ค่าเริ่มต้น bind พอร์ตไว้ที่ loopback และ SSO ปิดอยู่

Compose ชุดนี้ประกอบด้วย `postgres`, `redis`, `archive-init` (เตรียมโฟลเดอร์ archive), `migrate`, `gateway`, `worker` และ `web`

### ข้อควรรู้เมื่อปิด SSO

ในโหมด `auth.mode: disabled` ทุกคนที่เข้าถึงพอร์ตได้ **เป็น Owner** อย่า bind นอก loopback โดยไม่มี reverse proxy ที่ยืนยันตัวตน หรือเปิด SSO ก่อน

- gateway ไม่ยอม start ถ้า `listen` หรือ `public_url` ไม่ใช่ loopback เว้นแต่ตั้ง `auth.insecure_allow_remote: true` ซึ่งใช้กับ container ตอนพัฒนาเท่านั้น (`deploy/compose.yaml` ตั้งไว้ และ publish พอร์ตแค่ 127.0.0.1)
- gateway ตรวจ `Host` ของคำขอไปที่ `/admin`, `/auth` และ `/metrics` เพื่อกัน DNS rebinding (เว็บอื่นในเบราว์เซอร์ของคุณใช้ชื่อโดเมนที่ชี้มาที่เครื่องนี้เพื่ออ่านประวัติ prompt) จึงต้องเปิด Admin UI ผ่านที่อยู่เดียวกับ `public_url` ถ้า `public_url` เป็น loopback ใช้ `localhost`, `127.0.0.1` และ `[::1]` พอร์ตเดียวกันได้ ถ้าเปิดผ่านที่อยู่อื่น เช่น IP ในแลน จะได้ 403 ให้ตั้ง `public_url` ให้ตรงกับที่ใช้ ส่วน `/v1` และ `/healthz` ไม่ถูกตรวจ

## ตั้งค่า provider, model และ API key (ครั้งแรก)

ทำตามลำดับนี้ในหน้า Admin ได้เลย ไม่ต้อง restart อะไร

### 1) เพิ่ม Provider

หน้า **Providers** → **Add provider** เลือก preset (หรือ Custom) ใส่ชื่อ, base URL และ API key

![หน้า Providers และฟอร์ม Add provider](docs/images/providers-add.png)

Provider มาได้จาก 2 ที่:

- **Admin UI** (แนะนำ): เพิ่ม แก้ และลบได้เฉพาะ **Owner** (Admin และ Viewer เห็นรายการแต่แก้ไม่ได้) API key ถูกเข้ารหัสด้วย AES-256-GCM ด้วย `GATEWAY_ENCRYPTION_KEY` ก่อนเก็บใน PostgreSQL และไม่ถูกส่งกลับไปที่ UI อีก เมื่อแก้ provider เดิมโดยเว้นช่อง API key ว่าง key เดิมจะถูกเก็บไว้ ลบ provider ที่ model alias ยังใช้อยู่ไม่ได้
- **Config ของ operator** (`providers:` ใน YAML, key จาก `.env`): ใช้เมื่ออยากให้ credentials อยู่นอกฐานข้อมูล ถ้าชื่อซ้ำกับ provider ใน UI ค่าจาก config จะชนะ และในหน้า Providers จะแสดงเป็น "From the config file" ซึ่งแก้จาก UI ไม่ได้ (ในภาพ `anthropic` และ `openai` มาจาก config และยังไม่มี key จึงขึ้น Missing)

ชื่อ provider ใช้ตัวอักษร, ตัวเลข, `.`, `-` และ `_` ได้ไม่เกิน 64 ตัว ส่วน local servers (Ollama, vLLM, LM Studio, llama.cpp) ใน preset ชี้ไปที่ `host.docker.internal` เพราะ gateway รันใน container ถ้า endpoint ไม่ต้องใช้ auth ให้ใส่ API key เป็นค่าใดก็ได้ เช่น `none` ถ้า provider อยู่ในเครือข่ายภายในที่ใช้ชื่อโฮสต์หรือ CA ขององค์กร ต้องเพิ่ม `extra_hosts` และ mount CA ให้ container ของ gateway (ดูตัวอย่างใน `deploy/compose.local.yaml`)

### 2) สร้าง Model alias

หน้า **Models** → **Add alias** สร้างชื่อที่แอปจะเรียก (เช่น `chat-fast`) ชี้ไปที่ provider และ model ID จริงของบัญชีคุณ พร้อมราคา USD ต่อล้าน token

![รายการ model alias และฟอร์มแก้ alias](docs/images/models-edit.png)

| ช่อง | ความหมาย |
|---|---|
| Max input / output tokens | ขอบเขตของ alias นี้ ค่า input ใช้จองโควตาก่อนรันคำขอ ถ้าผู้เรียกส่ง `max_tokens` เกินจะถูกลดลงเหลือค่านี้ (ไม่ถูกปฏิเสธ) |
| Context window / Quantization | บันทึกว่า deployment เป็นอย่างไร ไม่ได้ตรวจกับ engine |
| ราคา input/output | ใช้ประมาณค่าใช้จ่ายและตรวจงบ key ที่มีงบต้องใช้โมเดลที่ตั้งราคาแล้ว |
| **For Ant Code** | รับรูปภาพ/PDF ได้ไหม, รองรับ thinking ไหม, thinking budget และ max output เริ่มต้น ส่งไปกับ `/v1/models` เว้นว่างเพื่อให้แอปตัดสินใจเอง |
| **Turn thinking off for every request** | ให้ gateway ส่ง `chat_template_kwargs: {enable_thinking: false}` ไปที่ upstream ทุกคำขอ ใช้กับโมเดลที่ "คิดก่อนตอบ" บน vLLM/TensorFold เพื่อไม่ให้ client ที่ timeout สั้นถูกตัดกลางคัน มีผลกับ **ทุกคนที่เรียก alias นี้** ถ้าผู้เรียกระบุ `chat_template_kwargs` เองในคำขอ ค่าของผู้เรียกชนะ |

Model config ใน YAML (`models:`) seed เฉพาะ alias ที่ยังไม่มี การแก้ alias ที่มีอยู่ให้ใช้ Admin UI/API `providers:` และ `models:` ใน YAML ว่างได้ (`{}`) เมื่อจัดการทั้งหมดผ่าน Admin UI

### 3) สร้าง API key

หน้า **API keys** → **Create key**

![รายการ API key และฟอร์ม Create API key](docs/images/keys-create.png)

- ช่อง **Permissions** (มีเมื่อสร้าง policy ไว้แล้ว) เลือกได้ 2 แบบ:
  - **Policy** ใช้ค่าจาก policy ที่เลือก และเปลี่ยนตามเมื่อแก้ policy ต้องใช้แบบนี้ถ้า key ต้องเรียก connector (ดู [Policies](#policies))
  - **Custom permissions** กำหนดโมเดลที่ key นี้เรียกได้, requests per minute, requests at once และงบรายเดือนเอง
- งบเป็น USD รีเซ็ตต้นเดือนตาม UTC งบ `0` คือไม่จำกัด
- **credential แสดงครั้งเดียวตอนสร้าง/หมุน** เก็บไว้ให้ดี ระบบเก็บเฉพาะ hash ทำให้ดูย้อนหลังไม่ได้ ถ้าลืมต้อง Rotate
- **Rotate** หมุน key (ออก credential ใหม่) ส่วน **Revoke** ยกเลิก key ทั้งสองมี dialog ยืนยันผลกระทบก่อนทำ

## เรียกใช้จาก client

```sh
# ตั้ง GATEWAY_API_KEY ผ่าน shell/session ของคุณก่อน
curl http://localhost:8080/v1/chat/completions \
  -H "Authorization: Bearer $GATEWAY_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"model":"chat-fast","messages":[{"role":"user","content":"สวัสดี"}],"max_tokens":256}'
```

ใช้กับ OpenAI SDK ได้โดยเปลี่ยน base URL เป็น `http://localhost:8080/v1` และใช้ gateway key เป็น API key

| Endpoint | ใช้ทำอะไร |
|---|---|
| `POST /v1/chat/completions` | Chat Completions (ข้อความ, tools, `response_format`, SSE) |
| `POST /v1/responses` | Responses API สำหรับ Codex แปลงเป็น chat completions ภายใน จึงใช้ key, นโยบาย, โควตา และการบันทึกชุดเดียวกัน |
| `GET /v1/models` | รายชื่อ alias ที่ผู้เรียกใช้ได้ พร้อม `context_window`, `max_output_tokens` และคุณสมบัติที่ alias ระบุ |
| `GET /v1/client-config` | ค่าที่แอปควรรู้ตอนล็อกอิน: model เริ่มต้น, ข้อความแจ้งเรื่องการบันทึก, จำนวนวันเก็บ และ Drones policy ของคนนั้น |
| `POST /v1/mcp`, `GET /v1/connectors` | เรียก tool ผ่าน connector ที่ Queen คุมสิทธิ์ (ดู [Connectors](#connectors-และเครื่องมืออีเมล)) |
| `/v1/jobs`, `/v1/link/workers` | งานตามเวลาและ worker (ดู [Workers และ Jobs](#workers-และ-jobs-สำหรับ-ant-drones)) |
| `/healthz`, `/readyz`, `/metrics` | สุขภาพและ metrics |

ข้อควรรู้เรื่อง API:

- Gateway รับชุดย่อยของ OpenAI อย่างเข้มงวด **ฟิลด์ที่ไม่รู้จักถูกปฏิเสธ (400 `invalid_request`) ไม่ได้ถูกตัดทิ้งเงียบ ๆ** ดูรายการที่รองรับใน [docs/compatibility.md](docs/compatibility.md)
- `response_format` (`text`, `json_object`, `json_schema`) ส่งต่อให้ provider แบบ OpenAI ได้ ส่วน Anthropic รองรับเฉพาะ `text`
- `chat_template_kwargs.enable_thinking` ส่งต่อได้ (เป็นตัวเลือก template เดียวที่รับ) เพื่อปิดการคิดของโมเดลบน vLLM/TensorFold ในคำขอเดียว
- ไม่ใส่ `max_tokens` จะได้ค่าเริ่มต้นเท่ากับ `default_max_tokens` ของ alias หรือ 1024 (ถ้าน้อยกว่าเพดานของโมเดล) สำหรับโมเดลที่คิดยาว ควรใส่ `max_tokens` ให้พอ หรือปิด thinking
- รูปภาพต้องเป็น data URL เท่านั้น (ไม่ดึง URL ภายนอกแทนผู้เรียก)
- Streaming: ถ้าไม่เห็น `[DONE]` ท้ายสตรีม ให้ถือว่าล้มเหลว Gateway ขอ usage ตอนท้ายสตรีมเสมอเพื่อคิดเงิน client ควรรับ chunk usage ที่ไม่มีข้อความได้
- รูปแบบ error: `{"error":{"type":"gateway_error","code":"...","message":"..."}}` และสถานะที่พบบ่อยดูใน [แก้ปัญหาที่พบบ่อย](#แก้ปัญหาที่พบบ่อย)

## ทัวร์ Admin UI

เมนูแบ่งเป็นกลุ่ม: **Traffic** (Overview, Requests, Playground), **Access** (API keys, Policies, People, Workers, Audit log), **Infrastructure**, **Setup** (Providers, Models, Connectors) และ **Settings** หน้า, ตัวกรอง และ request ที่เปิดอยู่เก็บไว้ใน URL จึงแชร์ลิงก์, bookmark และกด Back ได้ เช่น `/admin?view=requests&request=<id>&tab=timing`

### Overview

ตัวเลขสรุปแต่ละตัว (Traffic, Errors, P95 latency, Estimated spend) เป็นปุ่มเลือกกราฟ เลือกช่วง 24 ชั่วโมง / 7 วัน / 30 วัน และกรองตาม model หรือ API key ได้ ส่วน **Needs attention** ชี้ model/key ที่มี error พร้อมลิงก์ไปดู request ที่กรองแล้ว ตารางด้านล่างแสดงการใช้งานตามโมเดลและตาม key กราฟนับเฉพาะ inference requests ไม่นับ `/v1/models` ค่าใช้จ่ายเป็นการประมาณจากราคา token ที่ตั้งไว้ อาจต่างจากใบแจ้งหนี้ของ provider

### Requests และ Request Inspector

![รายการคำขอและแผง Inspector](docs/images/inspector-conversation.png)

- รายการอัปเดตทุก 3 วินาทีเมื่อเปิด **Live updates** แต่ละแถวมี timeline แสดงช่วงรอ output แรก ช่วง output และจุดที่จบด้วย error
- กรองได้ตาม model, API key, สถานะ, User ID และช่วงเวลา กด **Copy link to this view** เพื่อแชร์มุมมองเดียวกัน
- เปิด request แล้ว Inspector จะอยู่ข้างรายการ (เต็มจอบนมือถือ) มี 5 แท็บ:
  - **Conversation** บทสนทนา รวมถึง function arguments/results
  - **Attempts** การส่งต่อแต่ละครั้ง (รวมครั้งที่ retry)
  - **Timing** ไทม์ไลน์ของคำขอ
  - **Tools** tool calls ที่เกิดขึ้น
  - **Raw JSON** ข้อมูลดิบของคำขอ/คำตอบ/events
- เนื้อหาบทสนทนาไม่ถูกโหลดจนกว่าจะกด **Show request and response** การโหลดแต่ละครั้งตรวจสิทธิ์อ่าน payload และบันทึกใน Audit log (`request.payload_read`)
- **Open in Playground** นำ request มาเป็น draft โดยไม่ส่งซ้ำทันที

![แท็บ Timing ของ Inspector](docs/images/inspector-timing.png)

### Playground

![Playground: ส่งคำขอและดูคำตอบแบบ streaming](docs/images/playground.png)

ใส่ gateway API key ที่มีสิทธิ์ใช้ alias (เก็บเฉพาะในหน้านี้ ไม่ถูกบันทึกและไม่อยู่ในคำสั่ง cURL ที่คัดลอก) ปรับ system/user message และ parameters แล้วกด **Run request**

- รองรับ Stop generation และ Continue conversation
- tool calls แสดงผลให้ตรวจสอบ แต่ **ไม่ได้ execute tools อัตโนมัติ**
- Copy cURL ใช้ `$GATEWAY_API_KEY` แทน credential จริง ส่วน JSON ขั้นสูงต้องกด Apply JSON ก่อน Run
- คำขอจาก Playground ถูกบันทึกเหมือนคำขออื่น กด **View in Requests** เพื่อดู

### API keys

![รายการ API key](docs/images/keys.png)

ดูชื่อ, prefix, โมเดลที่ใช้ได้, rate limit, งบ และสถานะของแต่ละ key (ดูวิธีสร้างที่ [สร้าง API key](#3-สร้าง-api-key))

### Policies

![หน้า Policies](docs/images/policies.png)

Policy คือชุดของโมเดล, requests per minute, requests at once, งบรายเดือน และ connector ที่ใช้ได้ นำไปใช้ได้ 3 ทาง:

- **คนที่ล็อกอินผ่าน SSO** ได้ policy ผ่าน role ของตน (ดู [Settings → Roles](#settings)) ชื่อ policy จึงไม่ต้องตรงกับ group ของ IdP
- **Service client** ใช้ policy ชื่อ `client:<client id>`
- **Gateway API key** เลือก policy ได้หนึ่งชุดตอนสร้าง เมื่อแก้ policy ค่าของ key เปลี่ยนตามทันที แต่ละ key มีงบแยกของตัวเอง ส่วน key ที่กำหนด limit เองไม่ผูกกับ policy และใช้ connector ไม่ได้

คนที่ได้หลาย policy จะได้ชุดที่อนุญาตมากที่สุดรวมกัน ถ้า token จาก SSO ไม่มี policy เลยจะถูกปฏิเสธ (`no_access_policy`) ส่วน policy ที่ยังมี API key ใช้งานอยู่จะลบไม่ได้ ต้องเปลี่ยนไปใช้ key ใหม่แล้ว revoke key เดิมก่อน

### Audit log

![Audit log](docs/images/audit.png)

ทุกการเปลี่ยนแปลงถูกบันทึก **ก่อน** ทำจริง ดังนั้นความพยายามที่ล้มเหลวก็ปรากฏ (ลงท้ายด้วย `_attempt`) รวมถึงการอ่านบทสนทนา Audit trail แยกจาก retention ของบทสนทนา

### Workers

![หน้า Workers](docs/images/workers.png)

ลงทะเบียนเครื่อง edge ที่รัน ant-worker, ดู jobs และกำหนดว่าใครขับ worker ไหนได้ (ดู [Workers และ Jobs](#workers-และ-jobs-สำหรับ-ant-drones))

### Connectors

![หน้า Connectors](docs/images/connectors.png)

เพิ่ม MCP server ภายนอกที่ Ant Code เรียกผ่าน gateway credentials เก็บเข้ารหัสที่นี่และไม่ถูกส่งไปที่เครื่องใคร แล้วให้สิทธิ์ที่หน้า Policies

### Settings

ตั้งค่าทั้ง gateway โดยไม่ต้อง restart (Admin ดูได้, Owner แก้ได้) ทุกการเปลี่ยนถูกบันทึกใน Audit log

![Settings: Conversation logs](docs/images/settings-logs.png)

- **In force** สรุปค่าที่มีผลอยู่ตอนนี้
- **Conversation logs** เปิด/ปิดการเข้ารหัสบทสนทนา (ปิดต้องยืนยันใน dialog), การเก็บ payload ของ connector และจำนวนวันที่เก็บ (ดู [บันทึกบทสนทนา](#บันทึกบทสนทนาและที่เก็บข้อมูล))
- **Roles**, **Tool sets** และ **Single sign-on** (ดูถัดไป)
- **Company defaults**: model เริ่มต้น กฎ connector และข้อความแจ้งสำหรับแอป
- **Drones Policy** กำหนดว่า Codex ทำอะไรได้บ้าง
- **Email** ผู้ส่งและเซิร์ฟเวอร์เมลของเครื่องมืออีเมล

ธีมตามระบบ (สว่าง/มืด) หรือเลือกเองที่ตัวเลือกธีมบนแถบด้านบน ฟอนต์ถูกดาวน์โหลดตอน build และเสิร์ฟจาก console เอง จึงไม่มี request ไป Google ตอนใช้งาน

## ผู้ใช้ สิทธิ์ และ SSO

| Role ใน console | ทำอะไรได้ |
|---|---|
| **Viewer** | เห็นเมนูกลุ่ม Traffic (Overview, Requests, Playground) และ Setup (Providers, Models, Connectors) แบบดูอย่างเดียว ไม่เห็นกลุ่ม Access, Infrastructure และ Settings |
| **Admin** | ทุกอย่างของ Viewer + เมนู Access (API keys, Policies, People, Workers, Audit log), Infrastructure และ Settings (ดูค่าได้) |
| **Owner** | ทุกอย่างของ Admin + เปลี่ยนค่าที่กระทบทั้งระบบ: providers (credential ของ upstream), role ของคน, Settings และการสั่งงานใน Infrastructure |

สิทธิ์ **อ่านบทสนทนา (payload)** แยกจาก role และตั้งแยกต่างหาก

### เปิด SSO เมื่อต้องการ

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

ตั้ง redirect URI ใน IdP เป็น `<public_url>/auth/callback` แล้ว restart gateway ผู้ใช้ที่เข้าครั้งแรกจะเป็น Viewer ยกเว้น subject ที่อยู่ใน `admin_subjects` ซึ่งจะได้สิทธิ์ Admin และอ่าน payload ได้

สิทธิ์ที่ config ให้ยังตามค่า config ต่อไปตราบที่ไม่มีใครแก้ด้วยมือ: ลบ subject ออกจาก `admin_subjects` หรือ `owner_subjects` แล้วสิทธิ์นั้นจะถูกถอนเมื่อคนนั้นเข้าสู่ระบบครั้งถัดไป (หรือเรียกด้วย bearer token) และเพิ่ม subject เข้าไปก็จะยกสิทธิ์ให้ ส่วนสิทธิ์ที่ Owner แก้ในหน้า People จะไม่ถูก config เขียนทับ เว้นแต่ตั้ง `*_groups` ซึ่งทำให้ IdP เป็นผู้กำหนดสิทธิ์ทุกครั้งที่ login (ดูหมายเหตุใน [docs/keycloak.md](docs/keycloak.md))

- โหมด `disabled` ใช้ actor `anonymous` ที่มีสิทธิ์ Admin และอ่าน payload ได้ ไม่ต้องสร้าง user/session
- `/v1/*` รับ gateway API key เสมอ และเมื่อเปิด `oidc` ยังรับ access token จาก IdP ได้ด้วย คนได้สิทธิ์ตาม policy ของ role ที่ group ของเขา map ไว้หรือที่ให้ด้วยมือ ส่วน service client ใช้ policy `client:<client id>` (ดู [Keycloak setup](docs/keycloak.md) และ [docs/sso-setup.md](docs/sso-setup.md))
- OIDC ใช้ authorization code + PKCE + state + nonce, session อายุ 8 ชั่วโมง และ HttpOnly/SameSite cookie (Secure เมื่อ public URL เป็น HTTPS) Logout ลบ local session ไม่ได้ logout จาก IdP ทั้งองค์กร
- เครื่องมืออย่าง ant-drones ล็อกอินผ่าน Queen ด้วย device code ได้ ดู [docs/login-broker.md](docs/login-broker.md)

### Roles สำหรับ ant-drones / ant-worker

![Settings: Roles](docs/images/settings-roles.png)

Role หนึ่งประกอบด้วย **Tool set** (ให้ใช้ tool ได้ คือ ant-drones และ worker), **Policy** (ใช้โมเดลไหน เท่าไร) และสิทธิ์เข้า console (ไม่มี / Viewer / Admin / Owner กับสิทธิ์อ่านบทสนทนา) แล้ว map group ใน SSO ไปที่ role หรือให้ role รายคนในหน้า People คนที่มีหลาย group ได้ role ของทุก group รวมกัน คนที่ไม่มี role เลยเข้า console หรือใช้ tool ไม่ได้ (เลือก default role ได้ถ้าต้องการให้ทุกคนได้) รายชื่อ group ใน config (`owner_groups` ฯลฯ) ยังใช้ได้เสมอเป็นทางสำรอง ดู [docs/worker-roles.md](docs/worker-roles.md)

### Drones Policy: ขอบเขตของ Codex

![Settings: Drones Policy](docs/images/settings-drones.png)

ตั้งว่า Codex ทำอะไรได้ (sandbox, approvals, network, commands, web search, instructions) ทั้งระดับบริษัทและแต่ละ role ขั้นตอนคือแก้ draft → review → **Activate reviewed policies** ซึ่ง **Codex เองเป็นผู้บังคับใช้** ไม่ได้มีชั้นนโยบายของ Queen ซ้อนอีกชั้น แอปจะไม่สตาร์ต Codex ถ้ายังไม่มี policy

ส่วน **Export for IT** สร้าง `requirements.toml` ให้ Codex บนเครื่องปฏิเสธการตั้งค่าที่หลวมกว่านโยบาย แม้ใครสตาร์ตเอง ดู [docs/codex-deployment.md](docs/codex-deployment.md) และ [docs/codex-policy.md](docs/codex-policy.md)

`deny_rules` ของบริษัทรับเฉพาะกฎ connector แบบ `mcp(...)` ที่ gateway บังคับใช้กับทุกแอป ส่วน model, rate limit, งบ และ log บังคับที่ gateway

### Ant Code

แอปดึงค่าจาก `GET /v1/client-config` ตอนล็อกอินและทุกครั้งที่หน้าต่างกลับมา focus ได้แก่ model เริ่มต้น, ข้อความแจ้งเรื่องการบันทึก (ถ้าเว้นว่าง แอปจะบอกจำนวนวันที่เก็บและการเข้ารหัสเอง) และ Drones policy ของคนนั้น (`codex`)

## บันทึกบทสนทนาและที่เก็บข้อมูล

- PostgreSQL เป็น durable journal ของ capture events
- **การเข้ารหัสบทสนทนา** (หน้า **Settings → Conversation logs**, เปิดเป็นค่าเริ่มต้น): เมื่อเปิด prompt, คำตอบ และ tool traffic ถูกเข้ารหัส AES-256-GCM ด้วย `GATEWAY_ENCRYPTION_KEY` ก่อนเขียนลง database และ archive เมื่อปิด จะเก็บเป็นข้อความธรรมดา ใครที่อ่าน database, ไฟล์ archive หรือ backup ได้ก็อ่านบทสนทนาได้โดยไม่ต้องมีกุญแจและไม่มีบันทึกใน audit
  - เปลี่ยนได้เฉพาะ **Owner** (Admin ดูค่าได้) และทุกการเปลี่ยนถูกบันทึกใน Audit log (`settings.capture_encryption_on` / `_off`)
  - มีผลกับ request ที่เริ่มหลังการเปลี่ยน แต่ละ request จำโหมดของตัวเอง (`encrypted` ใน metadata) บทสนทนาที่เก็บไปแล้วจึงยังเปิดอ่านได้เสมอ และไม่ถูกเข้ารหัสหรือถอดรหัสย้อนหลัง
  - ไฟล์ archive ที่เข้ารหัสชื่อ `<id>.json.enc` ส่วนที่ไม่เข้ารหัสชื่อ `<id>.json`
  - API key ของ provider และ login state ของ SSO เข้ารหัสเสมอ ไม่ขึ้นกับค่านี้ จึงยังต้องตั้ง `GATEWAY_ENCRYPTION_KEY` ทุกกรณี
- Worker ย้าย events ไป filesystem archive (local/Compose) หรือ S3-compatible storage
- S3 bucket ต้องสร้างไว้ก่อน ตั้ง `capture.storage: s3`, `endpoint` เป็น host[:port] ไม่มี scheme และเลือก `secure` ให้ตรงกับ endpoint
- Gateway และ worker ต้องใช้ encryption key เดียวกันและเข้าถึง archive ชุดเดียวกัน
- เก็บ `GATEWAY_ENCRYPTION_KEY` ไว้อย่างถาวรและสำรองพร้อม database/archive การเปลี่ยนค่านี้ไม่ได้ re-encrypt logs เดิม
- Retention เริ่มต้น 30 วัน (`capture.retention_days`) Owner ตั้งค่าใหม่ได้ในหน้า **Settings** (1–3650 วัน หรือเว้นว่างเพื่อใช้ค่าใน config) วันหมดอายุถูกกำหนดตอน request เริ่ม การเปลี่ยนจึงมีผลกับ request ใหม่เท่านั้น เมื่อหมดอายุจะลบ request metadata, attempts, payload และ ledger ของ request นั้น monthly budget aggregates ยังคงอยู่ Audit trail แยกจาก retention นี้
- ไม่บันทึก Authorization, cookies หรือ provider API keys ใน capture metadata แต่ prompt/response อาจมีข้อมูลที่ผู้ใช้ส่งมาเองตามข้อกำหนด full capture

## Infrastructure: เฝ้า GPU และจัดการ replica

Infrastructure เป็นส่วนเสริมที่ **ปิดอยู่จนกว่าจะตั้งค่า** (gateway ให้บริการ inference ได้ตามปกติโดยไม่ต้องมีมัน) ประกอบด้วย collector แยกอีกหนึ่ง process (`cmd/infrastructure`) ที่อ่านสถานะเครื่อง GPU ผ่าน SSH แบบอ่านอย่างเดียว ไม่ใช้ sudo และไม่ติดตั้ง/สตาร์ต engine ให้ Admin UI เรียก collector ผ่าน gateway เท่านั้น เบราว์เซอร์ไม่คุยกับ collector ตรง ๆ

ยังไม่ได้เชื่อม collector หน้าจะขึ้นสถานะเริ่มต้นพร้อมลำดับขั้นให้ทำ:

![Infrastructure: สถานะเริ่มต้นและขั้นตอนถัดไป](docs/images/infrastructure.png)

**Guided setup** พาตั้งค่าทีละขั้นและยกเลิกกลางทางได้ (ที่บันทึกแล้วคงอยู่ ไม่ถูกย้อนกลับ) มี 2 แบบ: **Direct engine** (ลงทะเบียน engine ที่รันอยู่แล้ว ค้นหาโมเดล และสร้าง alias) หรือ **Managed pool** (หลาย replica ของโมเดลเดียวที่ Queen drain และกระจายงานให้)

![Infrastructure: Guided setup](docs/images/infrastructure-setup.png)

เมนูย่อย 9 หน้าใน 3 กลุ่ม:

| กลุ่ม | หน้า | มีอะไร |
|---|---|---|
| Essentials | Guided setup | ตัวช่วยตั้งค่า |
| Essentials | Machines & engines | การ์ดต่อเครื่อง (CPU/RAM/GPU/อุณหภูมิ/พลังงาน) และ engine ที่ลงทะเบียน เพิ่ม engine เป็น model alias |
| Essentials | History & alerts | ประวัติฮาร์ดแวร์, การแจ้งเตือน, speed test |
| Review and plan | Production readiness | รายการตรวจความพร้อม |
| Review and plan | Model management | alias, metadata และโมเดลที่ลงทะเบียน |
| Managed pools | Replicas & routing | replica ของโมเดลและนโยบายกระจายงาน |
| Managed pools | Deploy a model | ตัววางแผนการวาง, เปิดใช้โมเดล, canary rollout |
| Managed pools | Scaling & capacity | autoscaling, warm standby, workload scheduling, capacity benchmarks |
| Managed pools | Operations & maintenance | เหตุการณ์, การบำรุงรักษา, topology, configuration |

### เปิดใช้ Infrastructure

1. ที่เครื่อง GPU (Linux) สร้างบัญชี SSH ที่ไม่มีสิทธิ์พิเศษ ใช้กุญแจเฉพาะและตรวจ host key ไว้ล่วงหน้า (collector ไม่ยอมรับ host key อัตโนมัติ) ต้องมี `nvidia-smi` บนเครื่องนั้น และมี `ssh` บนเครื่องที่รัน collector
2. คัดลอก `configs/infrastructure.example.json` ไปเป็นไฟล์ของ operator นอก repo แล้วใส่เครื่องจริง `kind: gb10` สำหรับ DGX Spark, `kind: nvidia` สำหรับ GPU แยก ส่วน `engine_url` (ไม่ใส่ `/v1`) เป็นทางเลือก
3. สร้างความลับร่วมอย่างน้อย 32 ตัวอักษร (`openssl rand -hex 32`) ตั้งเป็น `QUEEN_INFRASTRUCTURE_TOKEN` ทั้งฝั่ง collector และ gateway ถ้าใช้ managed pool ต้องมี `QUEEN_INFRASTRUCTURE_ROUTING_TOKEN` **คนละค่า** อีกตัว
4. รัน collector: `go run ./cmd/infrastructure -config /path/to/infra.json` (ฟังที่ loopback `127.0.0.1:4190`)
5. เปิด gateway โดยตั้ง `QUEEN_INFRASTRUCTURE_URL=http://127.0.0.1:4190` กับ token ด้านบน ถ้า gateway อยู่ใน container ต้องใช้ endpoint ภายในที่ container เข้าถึงได้ (localhost ใน container ไม่ใช่เครื่อง host) ชุด Compose ใช้ `-f deploy/compose.infrastructure.yaml` ต่อท้าย (ไฟล์นี้แค่ส่ง environment ให้ gateway ไม่ได้สตาร์ต collector)
6. เปิด **Admin → Infrastructure** การดูเครื่องเป็นแบบอ่านอย่างเดียว ค่าที่อ่านไม่ได้แสดงเป็น "ไม่มี" ไม่ใช่ 0

เปิดให้เฉพาะ Queen เข้าถึง collector ใช้ TLS ถ้าข้ามเครื่อง และหมุน token แยกจาก inference keys รายละเอียดทั้งหมดของแต่ละหน้า (replica, routing, deploy, rollout, autoscaling, maintenance, capacity) และขอบเขต/ข้อจำกัด อยู่ใน [docs/infrastructure.md](docs/infrastructure.md) และแผนที่โค้ดใน [docs/ui-infrastructure-code-map.md](docs/ui-infrastructure-code-map.md)

## Workers และ Jobs (สำหรับ ant-drones)

```
ant-drones  ⇄  ant-queen  ⇄  ant-worker ── Codex app-server หนึ่งตัวต่อ session
 (คน, SSO)    ส่งต่อและตัดสิน   (เครื่อง edge)
```

- **ไม่มีอะไรเชื่อมเข้าไปหาเครื่อง edge** ตัว worker เป็นฝ่ายเชื่อมออกมาหา Queen และคงการเชื่อมต่อไว้ ส่วน ant-drones ก็เชื่อมมาที่ Queen
- เพิ่ม worker ที่หน้า **Workers → Add worker** จะได้ token ลงทะเบียนแบบใช้ครั้งเดียวกับคำสั่งให้รันบนเครื่อง edge แล้วกำหนดที่ **Who may drive which worker** ว่าบุคคล, group หรือ service client ไหนขับ worker ไหนได้ (ไม่ให้สิทธิ์ = ใช้ไม่ได้ แม้เป็น Owner)
- คำขอโมเดลและ connector ของ session ไปในนามของ **คนที่ขับ** จึงใช้โมเดล, rate limit, งบ และ connector ของคนนั้น และบันทึกใน request log ว่าเป็นของใคร session จบเมื่อ policy ของคนนั้นเปลี่ยน
- **Jobs** คือ prompt ที่ Queen ส่งให้ worker เองโดยไม่มีคนเฝ้า ตามเวลา (cron) หรือเมื่อระบบอื่นเรียก webhook ผลลัพธ์เก็บใน job runs และส่งอีเมลหาเจ้าของได้ ผู้ใช้สร้างและรัน job ของตัวเองใน Ant Code

เอกสาร: [worker-link](docs/worker-link.md) (การเชื่อมต่อ), [worker-codex](docs/worker-codex.md) (คำขอโมเดลในนามคน), [worker-jobs](docs/worker-jobs.md), [worker-roles](docs/worker-roles.md) และ [workers-in-drones](docs/workers-in-drones.md)

## Connectors และเครื่องมืออีเมล

- **Connectors** (`POST /v1/mcp`): MCP server ภายนอกที่จัดการในหน้า Connectors URL ต้องเป็น https และที่อยู่ภายในถูกปฏิเสธเว้นแต่ระบุช่วงเครือข่ายใน `connectors.allowed_cidrs` (ช่วงที่ครอบเครื่องนี้, loopback, link-local หรือ metadata ของ cloud ถูกปฏิเสธตอนเริ่ม) ตั้ง `timeout` และ `max_response_bytes` ได้
- **เครื่องมืออีเมล** (`email__send` ผ่าน `/v1/mcp`): ไม่มีให้จนกว่าจะมีหัวข้อ `email:` ใน config ผู้ส่งตายตัว ผู้รับต้องอยู่ใน `allowed_domains` และ agent เพิ่ม Cc, Bcc, header หรือผู้ส่งอื่นไม่ได้ รองรับ SMTP (STARTTLS/TLS/relay ภายใน) หรือ HTTP mail API ให้สิทธิ์ผ่าน policy หรือ key โดยใส่ `email` ใน connectors

## การตั้งค่า

ค่าทั้งหมดดูที่ `.env.example` และ `configs/example.yaml` (Compose ใช้ `configs/example.yaml` ส่วนการรันด้วย Go โดยตรงใช้ `configs/local.yaml`) ค่าใน YAML อ้างอิง environment ด้วย `${NAME}`

### ตัวแปร environment หลัก

| ตัวแปร | ใช้ทำอะไร |
|---|---|
| `DATABASE_URL`, `REDIS_URL` | การเชื่อมต่อ PostgreSQL / Redis |
| `GATEWAY_ENCRYPTION_KEY` | กุญแจเข้ารหัสบทสนทนา, API key ของ provider และ login state สร้างด้วย `openssl rand -base64 32` **สร้างครั้งเดียวและเก็บถาวร** |
| `POSTGRES_PASSWORD` | รหัสผ่านฐานข้อมูลของ Compose (ตัวอักษรและตัวเลขเท่านั้น เพราะอยู่ใน URL) ฐานข้อมูลที่สร้างไว้ก่อนมีค่านี้ใช้รหัส `gateway` |
| `OPENAI_API_KEY`, `ANTHROPIC_API_KEY` | key ของ provider ที่ประกาศใน config (ไม่จำเป็นถ้าเพิ่มผ่าน UI) |
| `OIDC_ISSUER`, `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET` | เมื่อเปิด SSO |
| `S3_ENDPOINT`, `S3_BUCKET`, `S3_ACCESS_KEY`, `S3_SECRET_KEY` | เมื่อใช้ S3 เก็บ archive |
| `GATEWAY_LISTEN`, `GATEWAY_PUBLIC_URL`, `GATEWAY_WEB_URL` | override ที่อยู่ที่ฟัง, ที่อยู่ที่ผู้ใช้เปิด และที่อยู่ของ web สำหรับ container |
| `QUEEN_INFRASTRUCTURE_URL`, `QUEEN_INFRASTRUCTURE_TOKEN`, `QUEEN_INFRASTRUCTURE_ROUTING_TOKEN` | เชื่อม collector (ดูหัวข้อ Infrastructure) |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | เปิดส่ง traces แบบ OTLP/HTTP |

### ส่วนสำคัญของ YAML

| ส่วน | ตัวอย่างค่า | หมายเหตุ |
|---|---|---|
| `listen`, `public_url`, `web_url` | `127.0.0.1:8080` | `public_url` คือที่อยู่ที่ผู้ใช้เปิด Admin ต้องตรงกับ redirect URI ของ SSO |
| `max_request_bytes` | `2097152` | เพดานขนาดคำขอ (เกินได้ 413) |
| `request_timeout`, `upstream_header_timeout`, `max_retries` | `10m`, `60s`, `1` | เวลาและการลองใหม่กับ upstream |
| `experimental_deferred_settlement` | `false` | ทดลอง: ปิดยอดงบของคำตอบที่ไม่ใช่ stream เบื้องหลัง ต้องมี worker ทำงานอยู่ ดู[ผลวัด](bench/gateway/phase5-s4.md) |
| `sign_in_per_minute` | `120` | จำนวนคำขอต่อนาทีต่อที่อยู่ client ไปยัง endpoint ก่อน sign-in |
| `trust_forwarded` | `false` | ตั้ง `true` เมื่ออยู่หลัง reverse proxy เพื่อใช้ที่อยู่จาก `X-Forwarded-For` เก็บ `false` เมื่อ client ต่อตรง ไม่งั้นใครก็แอบอ้างที่อยู่ได้ |
| `auth.*` | `mode: disabled \| oidc` | ดู [SSO](#ผู้ใช้-สิทธิ์-และ-sso) |
| `providers:`, `models:` | | seed ครั้งแรก ว่างได้ (`{}`) ถ้าจัดการผ่าน UI |
| `capture.*` | `retention_days: 30`, `storage: filesystem \| s3` | ดู [บันทึกบทสนทนา](#บันทึกบทสนทนาและที่เก็บข้อมูล) |
| `connectors.*`, `email:` | | ดู [Connectors](#connectors-และเครื่องมืออีเมล) |

ค่าที่ **อยู่ใน config เท่านั้น** (แก้ใน UI ไม่ได้): การเชื่อมต่อ (URL, database, Redis, encryption key), การตั้งค่า SSO (`issuer`, `client_id`, `groups_claim`, `service_audience`), storage ของ archive และ timeout/retry ส่วนที่เหลือที่เปลี่ยนใน UI ได้ถูกเก็บใน PostgreSQL

## ติดตั้งบนเซิร์ฟเวอร์จริง

`deploy/compose.yaml` เป็นชุดสำหรับพัฒนา (SSO ปิด, ทุกคนเป็น Owner) **อย่าใช้เป็น production ตามที่เป็นอยู่** สำหรับเซิร์ฟเวอร์:

1. **เปิด SSO** (`auth.mode: oidc`) และตั้ง `public_url` เป็น HTTPS ที่ผู้ใช้เปิดจริง
2. วาง reverse proxy ที่ทำ TLS หน้า gateway และต้องปล่อย SSE ได้ (gateway ส่ง `X-Accel-Buffering: no`) ถ้า proxy เป็นตัวส่งต่อที่อยู่ client ตั้ง `trust_forwarded: true`
3. ใช้ PostgreSQL และ Redis ที่สำรองข้อมูล และ **สำรอง `GATEWAY_ENCRYPTION_KEY` ไว้คู่กัน** ถ้าสูญเสียกุญแจ บทสนทนาที่เข้ารหัสและ API key ของ provider ใน DB ถอดไม่ได้
4. ใช้ `capture.storage: s3` (สร้าง bucket ไว้ก่อน) หรือ volume ที่คงทนสำหรับ archive ทั้ง gateway และ worker ต้องเห็น archive ชุดเดียวกัน
5. **อัปเกรด**: build image (`deploy/Dockerfile.gateway`, `deploy/Dockerfile.web`, และ `deploy/Dockerfile.infrastructure` ถ้าใช้) → รัน `migrate` ก่อน → จึงเริ่ม `gateway`, `worker` และ `web` ใหม่ migration เป็นส่วนที่ต้องทำก่อนเสมอ เช่น เพิ่มคอลัมน์ `operation` และ `first_output_at` (ข้อมูล timing เดิมที่ไม่มีการวัดจะแสดง "—")
6. แต่ละ image ควรติดแท็กเวอร์ชันชัดเจน (เช่น commit) เพื่อย้อนกลับได้เร็ว
7. ตรวจ `/readyz` หลัง deploy และดู [docs/verification.md](docs/verification.md)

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

เข้า UI ผ่าน gateway ที่ `http://localhost:8080/admin` เพื่อให้ UI และ API อยู่ origin เดียวกัน หากเปลี่ยน origin ให้แก้ `public_url` หรือ `GATEWAY_PUBLIC_URL` ด้วย

คำสั่งใน `Makefile`: `run`, `worker`, `migrate`, `web`, `check` (`go vet` + typecheck), `test` (`go test -race`), `generate` (sqlc)

## Observability

- `/healthz` ตรวจ process, `/readyz` ตรวจ PostgreSQL/Redis
- `/metrics` (Prometheus) ใช้ Admin authorization ตาม auth mode
- ตั้ง `OTEL_EXPORTER_OTLP_ENDPOINT` เพื่อเปิด HTTP OTLP trace export ไม่ตั้งค่านี้ tracing จะปิด ข้อมูล prompt/response ไม่ถูกใส่ใน traces
- ประวัติคำขอรายตัวดูได้ใน Requests และ Inspector

## พัฒนาและทดสอบ

```sh
go test -race ./...
go vet ./...
cd web && pnpm test:unit && pnpm typecheck && pnpm build
```

**Integration tests** ต้องใช้ฐานข้อมูลสำหรับทดสอบโดยเฉพาะ (ห้ามชี้ไปที่ฐานข้อมูลที่ใช้งานอยู่) แต่ละ fixture สร้างและลบ schema ของตัวเอง ใช้ Redis-compatible miniredis และ HTTP/OIDC/S3 simulators โดยไม่มีการเรียก LLM จริง

```sh
TEST_DATABASE_URL='postgres://gateway:gateway@localhost:5432/gateway_test?sslmode=disable' \
  go test -race ./...
```

**Browser tests** ครอบคลุม Admin → keys → inference → payload, Playground → Inspector → replay → Overview และ tool calls:

```sh
cd web
pnpm exec playwright install chromium
TEST_DATABASE_URL='postgres://gateway:gateway@localhost:5432/gateway_test?sslmode=disable' pnpm test:e2e
```

Browser fixture ใช้พอร์ต 18080 และ Next ใช้ 13000 หากมี Chromium อยู่แล้วตั้ง `PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH` ได้

Generate database queries หลังแก้ SQL:

```sh
go run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1 generate
```

**ลองกับ LLM จำลอง:** `deploy/mock-llm` เป็น upstream แบบ OpenAI ตัวเล็ก (ฟังที่ `0.0.0.0:9000`) ถ้าข้อความล่าสุดมีคำว่า "weather" จะตอบเป็น tool call และถ้ามี "think" จะส่ง `reasoning_content` เพิ่ม ใช้ทดลอง Admin UI โดยไม่ต้องมี API key จริง (`configs/local-mock.yaml`, `deploy/Dockerfile.mock`)

กติกาโค้ดของโปรเจกต์ (ชั้นของ clean architecture, การทดสอบ, การแยก commit) อยู่ใน `CLAUDE.md` ที่ราก monorepo ส่วนแผนที่โค้ดของ UI/Infrastructure อยู่ที่ [docs/ui-infrastructure-code-map.md](docs/ui-infrastructure-code-map.md)

## แก้ปัญหาที่พบบ่อย

| อาการ | สาเหตุที่พบบ่อย | วิธีแก้ |
|---|---|---|
| เปิด `/admin` แล้วได้ **403** (โหมดไม่มี SSO) | เปิดผ่านที่อยู่ที่ไม่ตรงกับ `public_url` (เช่น IP ในแลน) เพื่อกัน DNS rebinding | ตั้ง `public_url` ให้ตรงกับที่ใช้เปิด หรือเปิดผ่าน `localhost` |
| gateway ไม่ยอม start (โหมดไม่มี SSO) | `listen` หรือ `public_url` ไม่ใช่ loopback | เปิด SSO หรืออย่าเปิดนอก loopback (container พัฒนาตั้ง `insecure_allow_remote`) |
| **400 `invalid_request`** | คำขอมีฟิลด์ที่ gateway ไม่รู้จัก (ถูกปฏิเสธ ไม่ถูกตัดทิ้ง) หรือรูปแบบไม่ตรง | ลบฟิลด์นั้น หรือดู [docs/compatibility.md](docs/compatibility.md) ว่ารองรับอะไร |
| **401** | API key ไม่ถูกต้องหรือถูก revoke | สร้าง/หมุน key ใหม่ที่หน้า API keys |
| **402** | เกินงบรายเดือนของ key | ปรับงบที่ key หรือรอต้นเดือน (UTC) |
| **403 `model_not_allowed`** | key (หรือ policy) ไม่ได้รับอนุญาตให้ใช้ alias นั้น หรือพิมพ์ชื่อผิด | ให้สิทธิ์โมเดลที่ key/policy หรือตรวจชื่อ alias ที่ `/v1/models` |
| **429 `rate_limit`** | เกิน RPM หรือจำนวนคำขอพร้อมกันของ key | ลดความถี่/ลองใหม่แบบหน่วงเวลา หรือเพิ่มเพดานที่ key |
| **502 `upstream_unavailable`** | provider ตอบไม่ได้หรือช้าเกิน | ดูแท็บ Attempts ใน Inspector ว่าถึง upstream หรือไม่ และตรวจ base URL/สถานะ provider |
| ตอบถูกตัดกลางคัน / JSON ไม่ครบ ทั้งที่ `200` | โมเดลที่ "คิดก่อนตอบ" ใช้ token หมดก่อนตอบ (ค่าเริ่มต้น `max_tokens` 1024) | ส่ง `max_tokens` ให้พอ ใส่ `chat_template_kwargs: {"enable_thinking": false}` ในคำขอ หรือเปิด **Turn thinking off for every request** ที่ alias (กระทบทุกคนที่ใช้ alias นั้น) |
| หน้า Models ขึ้น **Provider key missing** | provider ที่ alias ชี้ไปยังไม่มี API key (เช่น provider จาก config ที่ยังไม่ได้ตั้ง `OPENAI_API_KEY`) | ตั้ง key ใน environment หรือเปลี่ยน alias ไป provider ที่มี key |
| หน้า Infrastructure ขึ้น **collector is not configured** | ยังไม่ได้ตั้ง `QUEEN_INFRASTRUCTURE_URL`/`TOKEN` | ทำตาม [เปิดใช้ Infrastructure](#เปิดใช้-infrastructure) |
| เปิดบทสนทนาเก่าไม่ได้หลังเปลี่ยนเครื่อง | `GATEWAY_ENCRYPTION_KEY` ไม่ตรงกับตอนบันทึก | ใช้กุญแจเดิม ระบบไม่ re-encrypt ให้ |
| คำขอหยุดค้างที่ `running` หลัง process ล้ม | worker ยังไม่ได้กู้สถานะ | ตรวจว่า `worker` ทำงานอยู่ มันจะกู้สถานะคำขอที่ค้างให้ |

## เอกสารเพิ่มเติม

| เรื่อง | ไฟล์ |
|---|---|
| สถาปัตยกรรมและข้อรับประกัน | [docs/architecture.md](docs/architecture.md) |
| ขอบเขตและความเข้ากันได้ของ API | [docs/compatibility.md](docs/compatibility.md), [api/openapi.yaml](api/openapi.yaml) |
| Responses API สำหรับ Codex | [docs/responses-api.md](docs/responses-api.md) |
| SSO / Keycloak / ล็อกอินผ่าน Queen | [docs/sso-setup.md](docs/sso-setup.md), [docs/keycloak.md](docs/keycloak.md), [docs/login-broker.md](docs/login-broker.md) |
| เชื่อม MCP server ของระบบภายนอก (ส่งให้ผู้พัฒนาฝั่งนั้น) | [docs/connect-mcp-server.md](docs/connect-mcp-server.md) |
| นโยบาย Codex และการ deploy ให้เครื่อง | [docs/codex-policy.md](docs/codex-policy.md), [docs/codex-deployment.md](docs/codex-deployment.md) |
| Workers และ Jobs | [docs/worker-link.md](docs/worker-link.md), [docs/worker-codex.md](docs/worker-codex.md), [docs/worker-jobs.md](docs/worker-jobs.md), [docs/worker-roles.md](docs/worker-roles.md), [docs/workers-in-drones.md](docs/workers-in-drones.md) |
| Infrastructure (GPU, replica, autoscaling) | [docs/infrastructure.md](docs/infrastructure.md), [docs/ui-infrastructure-code-map.md](docs/ui-infrastructure-code-map.md) |
| การตรวจสอบก่อนใช้งานจริง | [docs/verification.md](docs/verification.md) |
