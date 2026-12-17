# AntQueen UI และ Infrastructure — แผนที่โค้ด

อ่านจาก `HEAD ed67027` และ working tree วันที่ 15 ธันวาคม 2026 โดย Infrastructure V4.18–V4.24 เข้า main ที่ `9f12ca3` (PR #29) คู่มือภาษาไทยใน Downloads เป็นบริบทของฟีเจอร์ ส่วนหน้านี้ใช้ค้นจุดเริ่มอ่าน implementation

## Base UI และ spacing

- [page.tsx](../web/src/app/page.tsx) เป็นทางเข้าหน้า console ส่วน [layout.tsx](../web/src/app/layout.tsx) โหลด global CSS, theme script และฟอนต์ Inter, IBM Plex Sans Thai, JetBrains Mono
- [dashboard.tsx](../web/src/components/dashboard.tsx) ประกอบ shell, navigation และหน้าต่าง ๆ รวมถึง Infrastructure โดยส่ง `generation`, `owner` และ callback refresh catalog ลงไป
- [ui.tsx](../web/src/components/ui.tsx) รวม `StatusPill`, `Empty`, `ErrorNote`, `PanelHeading`, `ConfirmDialog` และ `CloseIcon` ส่วน [icons.tsx](../web/src/components/icons.tsx) และ [theme.tsx](../web/src/components/theme.tsx) ดูแลไอคอนและธีม
- [globals.css](../web/src/app/globals.css) กำหนดสี, radius, ความสูง control, focus, shell, panel, dialog และ responsive layout ระยะห่างอยู่ตาม selector เช่น `.field` 6px, `.actions` 8px, `.form-pair` 14px และ `.stack` 18px หน้า Infrastructure ใช้ `.stack-panels` จัดลำดับ panel
- [api.ts](../web/src/lib/api.ts) เติม prefix `/admin/api` และ header ของ console จัดการ JSON, 204 และ `APIError` ส่วน helper อื่นอยู่ใน [web/src/lib](../web/src/lib)

## Gateway และ Infrastructure

- [cmd/gateway/main.go](../cmd/gateway/main.go) เป็นจุดเริ่ม gateway และ [router.go](../internal/transport/http/router.go) ผูกเส้นทาง public inference กับ Admin API แยกกลุ่ม action สำหรับ Owner
- [gateway.go](../internal/gateway/gateway.go) ดูแล Chat Completions ตั้งแต่ authentication, model policy, quota และ capture ถึง upstream request ส่วน [responses.go](../internal/gateway/responses.go) ใช้เส้นทางร่วมและแปลงรูปแบบ Responses API
- [cmd/infrastructure/main.go](../cmd/infrastructure/main.go) ประกอบ Collector, NodeRegistry, Fleet และ Analytics ของ controller แยกจาก gateway ส่วน [http.go](../internal/infrastructure/http.go) เป็น HTTP entry point ของ controller
- [infrastructure.tsx](../web/src/components/infrastructure.tsx) poll node snapshot ทุก 5 วินาทีพร้อม abort ตอน unmount หรือ generation เปลี่ยน การเปิด setup wizard ใช้หน้าของ wizard ส่วน collector ที่ปิดหรือมี error จะแสดง panel เพียงบางชุด
- กลุ่ม UI อยู่ใน [web/src/components](../web/src/components) ไล่จาก setup, node registry, engine onboarding, model inventory และ placement ไปถึง activation, rollout, autoscaling, scheduling, operations, maintenance, topology, replicas, routing, configuration, capacity และ analytics
- ฝั่ง controller เริ่มจาก [monitor.go](../internal/infrastructure/monitor.go) และ [node_registry.go](../internal/infrastructure/node_registry.go) สำหรับ telemetry และ inventory จากนั้นดู [replicas.go](../internal/infrastructure/replicas.go) และ [routing.go](../internal/infrastructure/routing.go) สำหรับ fleet และ admission รวมถึง [scheduling.go](../internal/infrastructure/scheduling.go), [token_admission.go](../internal/infrastructure/token_admission.go), [render_admission.go](../internal/infrastructure/render_admission.go) และไฟล์ `qualification*` สำหรับ policy และ qualification

## Capacity

- [capacity-management.tsx](../web/src/components/capacity-management.tsx) poll ทุก 3 วินาที แสดง target, preset, การวัด, การเปรียบเทียบ และคำแนะนำ ฝั่ง UI ตรวจ Owner, readiness, cooldown, available slots และ bounds ของแผนก่อนส่ง POST
- [infrastructure_capacity.go](../internal/transport/http/infrastructure_capacity.go) เชื่อม `GET /admin/api/infrastructure/capacity-benchmarks` และ `POST /admin/api/infrastructure/capacity-benchmarks/{id}` เข้ากับ controller
- [capacity_benchmark.go](../internal/infrastructure/capacity_benchmark.go) ตรวจแผนและ limits, ประเมิน target, จอง slots และรัน synthetic benchmark เป็นรอบ ส่วน [performance.go](../internal/infrastructure/performance.go) จัด preset, สรุป latency และ throughput และเทียบผลเมื่อเงื่อนไขของ workload ใกล้เคียงกัน
- Capacity benchmark ให้คำแนะนำสำหรับการปรับค่า ส่วนการบังคับใช้ cap และการจัดคิวจริงอยู่ใน routing และ scheduling หากแก้ contract ให้ตรวจทั้ง UI, transport และ Go types พร้อม [capacity E2E](../web/tests/e2e/infrastructure-capacity.spec.ts) และ Go tests ชื่อเดียวกับไฟล์หลัก

## สถานะ working tree ตอนอ่าน

มีงานค้างเดิม 6 ไฟล์ใน monitor, node registry, shared UI และ node E2E โดย `ui.tsx` เพิ่ม tone สำหรับ online/degraded/offline และ collector แยก probe slots ระหว่าง config nodes กับ registry nodes ข้อมูลส่วนนี้อ้างถึง working tree ณ เวลาที่อ่าน
