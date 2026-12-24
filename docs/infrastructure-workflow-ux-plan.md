# Ant Queen · แผนปรับ Infrastructure ให้สั่งงาน DGX และ GPU ได้จริง

**สถานะ** แผนเสนอสำหรับพัฒนาและทดสอบ • 23 ธันวาคม 2026 • ยังไม่ได้ติดตั้งหรือสั่งงานฮาร์ดแวร์

**เป้าหมายของรุ่นแรก** ผู้ดูแลเปิดหน้า Machines เลือกเครื่องและโมเดลที่ทีมระบบเตรียมไว้ สั่งเริ่มบริการ ตรวจว่าโมเดลใช้ GPU ถูกตัว ทดลอง inference และเปิดรับงานผ่าน Queen ได้ จากนั้นปิดรับงานและหยุดบริการเดิมได้โดยไม่ตัดคำขอที่กำลังทำงาน

**เกณฑ์ผ่าน** ต้องมีผลจาก DGX Spark / GB10 จริงอย่างน้อยหนึ่งเครื่องและ Linux ที่ใช้ NVIDIA GPU แบบแยกจริงอย่างน้อยหนึ่งเครื่อง ประเมินแยกตามรุ่นเครื่องและ engine ที่ทดสอบ ถ้าผ่านเพียงแบบเดียวให้ประกาศรองรับเฉพาะแบบนั้น

**ความคืบหน้า 23 ธันวาคม 2026** ทำ “PR แรกที่แนะนำ” ในข้อ 6 แล้วในโค้ด คือส่วนอ่านอย่างเดียวของ P1 และตัวตรวจความพร้อมของ P0

| ระยะ | ทำแล้ว | ยังเหลือ |
|---|---|---|
| P0 | [ตัวตรวจแบบอ่านอย่างเดียวและตารางความสามารถ](../deploy/infrastructure/pilot/README.md) | GB10 (23 ธันวาคม 2026) และ discrete GPU คือ RTX 5090 กับ vLLM (24 ธันวาคม 2026) ผ่านแล้ว |
| P1 | capabilities API, หน้า Machines และหน้ารายละเอียด, `ssh_port` ที่ใช้ร่วมกันทั้งตรวจและสั่งงาน, fixture ครบ 5 สถานะ | H01 และ H02 ผ่านที่ controller กับ GB10 จริงแล้ว: อ่านเครื่องได้, ปฏิเสธ host key ผิดโดยไม่ส่งคำสั่ง, คำสั่งไปพอร์ตเดียวกับที่ตรวจ (พอร์ต non-default ทดสอบผ่าน tunnel) สิทธิ์ของทุกเส้นทางและปุ่มในหน้าเว็บมีเทสต์อัตโนมัติแล้ว ยังขาดการลองด้วยบัญชี SSO จริง และพอร์ตที่ไซต์ใช้จริง |
| P2 | บันทึกคำสั่งที่ทนต่อการ restart, กันกดซ้ำ, สถานะ Unknown, ตรวจ GPU และ revision ก่อนเปิดรับงาน, จอง GPU, ยืนยันก่อน drain ตัวสุดท้าย, unit และ wrapper ตัวอย่าง ผ่าน H03, H04, H06 และ H07 บน GB10 จริงกับ TensorFold และบน RTX 5090 จริงกับ vLLM | ชนกับงาน autoscaling บนเครื่องจริง (ส่วนหนึ่งของ H03 ผ่านกับเครื่องจำลองแล้ว) |
| P3 | ตามรอยคำขอ request → attempt → pool → replica → operation → GPU, รายละเอียดก่อนยืนยัน Start, ผลกระทบต่อ provider, alias, policy และ key ก่อน drain, stop หรือ restart, ขั้นตอนต่อจากเปิดรับงานไปถึง provider, alias, สิทธิ์ และ Playground, ยืนยัน downtime ก่อน rollback ตัวสุดท้าย ผ่าน H05 บน GB10 และ RTX 5090 จริง และผ่านบางส่วนของ H08 (rollback ไม่หยุด engine, ยกเลิก prepare ไม่หยุด engine) กับ H09 (บล็อกตัวสุดท้าย) | คืนงานไปยัง replica ที่สอง (H08) และตรวจ provider ที่ยิงตรง (H09) บนเครื่องจริง ทั้งสองข้อผ่านกับเครื่องจำลองแล้ว และทำผ่านหน้าเว็บจนจบ |
| P4 | [คู่มือกู้คืน](infrastructure-recovery.md) พร้อมตารางซ้อม | ซ้อมบนเครื่อง lab, ให้ IT Admin ทดลองทำตั้งแต่ต้นจนจบ (U01) แล้วจึงรวมเมนูเหลือ 4 หน้าและเปลี่ยนหน้าเริ่มต้นเป็น Machines |

ทดสอบบน GB10 ครั้งแรกพบและแก้แล้ว 3 เรื่องที่เครื่องจำลองไม่พบ: ตรวจ metrics เร็วเกินไปหลัง smoke test ทำให้ activate ไม่ผ่านและ benchmark หยุดกลางคัน, หน้า activation เสนอปุ่ม Start ทั้งที่ GPU ยังไม่ว่าง และสคริปต์ที่ checkout บน Windows รันบน Linux ไม่ได้

ทดสอบบน RTX 5090 พบและแก้อีก 1 เรื่อง: โมเดลแบบคิดก่อนตอบ activate ไม่ผ่าน เพราะคำตอบสั้นของ smoke test มีแต่ส่วนความคิด (`reasoning`) ซึ่งระบบไม่นับว่าเป็น output

## 1. ขอบเขตที่ผู้ใช้ควรเข้าใจ

| สิ่งที่ต้องการ | รุ่นแรก | เงื่อนไข |
|---|---|---|
| ดูสถานะเครื่องและ GPU | SSH อ่านข้อมูล พร้อมเวลาที่วัดล่าสุด | เครื่องที่เชื่อมต่อได้อาจยังไม่มีสิทธิ์ควบคุม |
| ใช้ engine ที่รันอยู่ | ตรวจ endpoint ค้นหาโมเดล ทดสอบ และสร้าง alias | การเชื่อมต่อ API ไม่ให้สิทธิ์หยุด process |
| สั่งเริ่ม หยุด หรือ restart | ควบคุมบริการ inference ที่ลงทะเบียนไว้บนเครื่องเป้าหมาย | ใช้ชุดคำสั่งที่ operator อนุมัติและตรวจสถานะได้ |
| เลือก GPU | เลือกเฉพาะชุดอุปกรณ์ที่ตรงกับ profile ที่ติดตั้ง | ถ้าไม่มีชุดที่ตรง ให้แสดงวิธีขอเพิ่ม profile |
| ส่งงานเข้าเครื่องหรือย้ายงานออก | ตรวจความพร้อม เปิดรับงาน หยุดรับงานใหม่ รอคำขอเดิมจบ | แสดงผลกระทบต่อ pool, alias และผู้ใช้ก่อนยืนยัน |
| ปิดเปิดไฟเครื่อง รีบูต OS รีเซ็ต GPU เปลี่ยน driver หรือ MIG | นอกขอบเขตรุ่นแรก | แยกเป็นงานควบคุมฮาร์ดแวร์เฉพาะรุ่นและสิทธิ์ต่างหาก |

รุ่นแรกใช้เครื่อง Linux ที่เปิดอยู่ มี driver, runtime, โมเดลและ service พร้อมแล้ว การติดตั้ง driver อัตโนมัติ ดาวน์โหลดโมเดลตามข้อความจาก browser และ distributed inference ข้ามหลายเครื่องเป็นงานแยก ห้ามแสดงคำว่า “Deploy ได้” จนกว่า Queen จะตรวจพบเส้นทางสั่งงานที่ใช้ได้จริง

## 2. ฐานที่ตรวจจากโค้ด

| หลักฐาน | พฤติกรรมปัจจุบัน | สิ่งที่จะเปลี่ยน |
|---|---|---|
| [เมนู Infrastructure](../web/src/components/infrastructure.tsx#L24) | 9 หน้าย่อย มีขั้นตอน setup, placement, activation, rollout และ routing แยกกัน | รวมทางเข้าตามงานและรักษาลิงก์เก่า |
| [Controller startup](../cmd/infrastructure/main.go#L36) และ [Node registry](../internal/infrastructure/node_registry.go#L34) | Registry ที่ UI เพิ่มถูกส่งให้ Collector ส่วน Fleet เริ่มจาก config | แสดงระดับสิทธิ์รายเครื่อง ผูกเครื่องที่ตรวจพบกับ profile ของ operator อย่างชัดเจน |
| [SSH สำหรับ registry](../internal/infrastructure/node_registry.go#L214) และ [Fleet runner](../internal/infrastructure/replicas.go#L204) | Registry ส่งพอร์ต SSH ที่กำหนด ส่วนเส้นทางสั่ง lifecycle ใน Fleet ยังไม่ได้ส่งพอร์ตดังกล่าว | ใช้ connection spec และ host key เดียวกันทั้งตรวจและสั่งงาน |
| [Deployment review](../internal/infrastructure/deployment_wizard.go#L98) | เลือก profile ที่มีอยู่ การ register บันทึกสมาชิกแบบ drained ตัวเลือก memory device เป็นข้อมูลประกอบ | แสดงอุปกรณ์จริงที่ profile จะใช้ ตรวจหลักฐานหลัง start |
| [Replica actions](../internal/infrastructure/replicas.go#L446) | มี SSH เรียก script จริงแล้ว ต้องมี script บนเครื่อง ปัจจุบัน static replica บางกรณี start แล้ว active ได้ทันที | เส้นทางใหม่ใช้ managed activation ที่ไม่เปิด traffic จนผ่าน verify แยก legacy ให้ชัด |
| [Activation](../internal/infrastructure/activation.go#L187) | มี prepare/start, verify, activate, rollback, cancel พร้อม run ID | นำมาแสดงเป็นขั้นตอนต่อเนื่อง ไม่สร้างชุดคำสั่งซ้ำ |
| [Engine adapters](../internal/infrastructure/engines/registry.go#L78) และ [idle checks](../internal/infrastructure/replicas.go#L526) | มีตัวอ่าน metrics สำหรับ vLLM, TensorFold, SGLang, llama.cpp ส่วน generic OpenAI ตรวจ idle ไม่ได้ | เปิดปุ่มตามหลักฐานจริง ห้ามตีความ metrics ที่หายเป็นศูนย์ |
| [Admin routes](../internal/transport/http/router.go#L217) และ [action guard](../internal/transport/http/infrastructure.go#L83) | Owner สั่ง lifecycle ผ่าน gateway มี audit และตรวจเส้นทาง provider ที่ยิงตรง | รักษาเงื่อนไขเดิมทุกช่องทาง รวมถึงปุ่มใหม่และ retry |

[ไฟล์ตัวอย่าง](../configs/infrastructure.replicas.example.json) ระบุ path ของ script เท่านั้น ยังไม่ยืนยันว่าเครื่องปลายทางติดตั้ง script หรือ unit นั้นแล้ว ต้องตรวจบนเครื่องที่ได้รับอนุญาตในระยะทดสอบจริง

## 3. โครงสร้างหน้าจอใหม่

ให้ Infrastructure เปิดที่ **Machines** และเหลือ 4 ทางเข้าหลัก ใช้คำว่า “บริการโมเดล” ในหน้าปกติ แสดง replica ID, profile และ revision ในรายละเอียดสำหรับทีมระบบ

| หน้าหลัก | งานหลัก | ย้ายมาจาก |
|---|---|---|
| Machines | ดูเครื่อง เพิ่มเครื่อง ตรวจการเชื่อมต่อ ดู GPU และบริการที่กำลังใช้ | Machines & engines, Guided setup, History รายเครื่อง |
| Deployments | เริ่มบริการ ตรวจและเปิดรับงาน ดูสถานะ หยุดหรือย้อนกลับ | Deploy a model, Activation, Model management ส่วนที่เกี่ยวกับเครื่อง |
| Pools & routing | ดูปลายทางที่รับงาน ความจุ และคำขอที่ค้าง | Replicas, Routing, Scaling, Standby, Scheduling |
| Operations | ติดตามคำสั่งที่ยังไม่จบ ดูเหตุขัดข้องและประวัติ | History & alerts, Maintenance, Operations, Readiness |

**Advanced** อยู่ในบริบทที่เกี่ยวข้อง เช่น Capacity tests ในหน้า pool, Cluster และ Configuration ใน Operations ส่วน Canary อยู่หลัง Deploy สำเร็จ เก็บ URL เดิมด้วย mapping ในตัวแปลง navigation เดิม ปุ่ม Back ต้องกลับมาที่เครื่องและตัวกรองเดิม

### Machines • ตัวอย่างก่อนเชื่อมต่อข้อมูลจริง

```text
Infrastructure / Machines                         [ + Add machine ]

3 machines   1 serving   1 ready to start   1 needs attention
[ Search machine or model       ]  [ All states ▾ ]  [ All pools ▾ ]

Machine          Memory                 Service          Traffic      Action
spark-lab        Shared 72 / 128 GB     coding-small     Serving      Open
gpu-lab          GPU 0 •  3 / 24 GB     Stopped          Off          Start model
gpu-test         Last seen 12 min ago   Unknown          Unknown      Diagnose
```

ตัวเลขทั้งหมดเป็นข้อมูลสมมติ เวลาที่อ่านล่าสุดต้องเห็นได้ทันที ถ้าข้อมูลหมดอายุให้เก็บค่าล่าสุดพร้อมเวลาและคำว่า Stale ใช้ Unknown เมื่อไม่เคยอ่านได้ ห้ามแทนด้วย 0 หรือสีเขียว

### Machine detail • หน้าตัดสินใจหลัก

```text
Machines / gpu-lab                   Managed · Verified 8s ago
[ Start model ]  [ Run checks ]  [ More ▾ ]

Hardware             Engine                    Traffic
GPU 0 · 24 GB        vLLM · Stopped            Off
GPU 1 · 24 GB        No service assigned       Off

[ Services ] [ GPUs & memory ] [ Activity ] [ Settings ]

coding-small         GPU 0    Ready to start   [ Start ]
vision-large         GPU 1    Missing model    [ View requirements ]
```

- คลิกเครื่องแล้วเห็นเหตุผลที่ทำงานไม่ได้พร้อมปุ่มแก้ไข เช่น “SSH ผ่าน แต่ไม่มี profile ที่ได้รับอนุญาต” → View setup requirements
- แยกสถานะการเชื่อมต่อ สถานะบริการ และการรับ traffic เสมอ เช่น เครื่องออนไลน์ บริการรันอยู่ แต่ยังไม่เปิดรับคำขอ
- แสดง GPU UUID แบบย่อในตารางและค่าเต็มที่คัดลอกได้ในรายละเอียด ใช้ชื่อการ์ดกับหมายเลขเพื่ออ่านง่าย
- บนมือถือใช้การ์ดเรียงตามเครื่อง แสดงปุ่มหลักหนึ่งปุ่ม ที่เหลืออยู่ใน More แถบยืนยันต้องแสดงชื่อเครื่องและบริการแม้เลื่อนหน้าจอ
- ใช้ข้อความกับไอคอนร่วมกับสี ปุ่มที่ใช้ไม่ได้ต้องมีเหตุผลที่อ่านได้ด้วยคีย์บอร์ดและ screen reader

## 4. Workflow ที่ต้องทำจนจบได้

### A. เพิ่มเครื่องครั้งแรก

1. เลือก **Add machine** แล้วระบุเป้าหมาย “Monitor GPU”, “Connect running engine” หรือ “Manage model services” อธิบายสิทธิ์ที่ต้องใช้ก่อนกรอกข้อมูล
2. ขอเฉพาะชื่อ ที่อยู่ พอร์ต ผู้ใช้ และ credential reference ที่ operator เตรียมไว้ กรณีต่อ API โดยตรงใช้ฟอร์ม Engine เดิมโดยไม่บังคับ SSH
3. ทดสอบ SSH และยืนยัน fingerprint จากแหล่งที่เชื่อถือได้ ตรวจ allowlist และ binding กับเครื่องจริง ห้ามยอมรับ host key ที่เปลี่ยนเอง
4. แสดงผลรายข้อแยก SSH, GPU inventory, runtime, service profile, model files, endpoint, metrics และการเชื่อมต่อจาก controller
5. บันทึกแล้วแสดงความสามารถจริง ถ้าเครื่องอยู่ใน registry อย่างเดียวให้เป็น Monitor only แสดงคำขอผูก profile สำหรับ operator ได้ทันที
6. เมื่อผูกสำเร็จให้ตรวจซ้ำและแสดง **Start model** เฉพาะเมื่อ backend ส่งว่าสั่งได้ ไม่มีการเริ่มบริการจากการเพิ่มเครื่องโดยอัตโนมัติ

### B. เปิดบริการบนเครื่องที่จัดการได้

```mermaid
flowchart TD
  A[เลือกเครื่องและโมเดล] --> B[ตรวจ profile และอุปกรณ์]
  B -->|ไม่ผ่าน| C[แสดงข้อที่ต้องแก้]
  C --> B
  B -->|ผ่าน| D[ตรวจผลกระทบและยืนยัน]
  D --> E{บริการรันอยู่หรือยัง}
  E -->|ยัง| F[Start ด้วย profile ที่อนุมัติ]
  E -->|รันอยู่และตรงกัน| G[Prepare โดยไม่สั่ง start ซ้ำ]
  F --> H[พิสูจน์ service และ GPU ที่ใช้งาน]
  G --> H
  H --> I[Verify model และ smoke test ขณะ drained]
  I -->|ผ่าน| J[เปิดรับงานเมื่อ Owner ยืนยัน]
  I -->|ไม่ผ่าน| K[คง traffic off และเปิดรายละเอียด]
  J --> L[ทดสอบผ่าน alias ใน Playground]
```

**หน้าต่างยืนยันก่อน Start** แสดง machine, service, engine, model revision, GPU หรือหน่วยความจำร่วม, pool, alias ที่เกี่ยวข้อง และบริการอื่นที่อาจได้รับผลกระทบ สรุปสิ่งที่จะเกิดขึ้นด้วยข้อความ “เริ่มบริการบน gpu-lab โดยยังไม่ส่งคำขอของผู้ใช้” ปุ่มหลัก **Start on gpu-lab**

**หน้าความคืบหน้า** แสดง Accepted → Starting → Loading → Verifying → Ready for traffic → Serving เฉพาะขั้นที่มีหลักฐาน ถ้า runtime ไม่รายงาน loading ให้ใช้ Waiting for engine พร้อมเวลาที่ผ่านไป ห้ามแสดงเปอร์เซ็นต์สมมติ กดออกจากหน้าแล้วเปิด Operations ติดตามต่อได้

**หลัง Verify** ใช้ provider และ alias ที่มีอยู่เมื่อ mapping ตรง หากยังไม่มีให้เสนอการสร้างผ่านฟอร์มเดิม โดย prefill pool, model ID และขีดจำกัดที่ยืนยันได้ ราคาไม่ทราบให้ใช้ขั้นตอน Fix pricing เดิม ห้ามสร้าง direct provider ชี้เข้า managed replica จนข้ามการ drain ของ pool ให้ทดสอบผ่าน Playground ด้วยสิทธิ์และงบของคีย์ตามปกติ

### C. หยุดบริการหรือซ่อมบำรุง

1. **Review impact** แสดง pool ที่รับงานอยู่ จำนวนคำขอที่ยังไม่จบ ทางรับงานสำรองที่ผ่าน readiness และ alias, policy, key ที่เกี่ยวข้อง ใช้ Change impact เดิมเสริมด้วยข้อมูลจาก Fleet
2. ถ้าเป็นตัวสุดท้ายที่ให้บริการ ให้บล็อกการหยุดปกติ เสนอเพิ่มเครื่องสำรอง หรือใช้ขั้นตอน downtime ที่ได้รับอนุมัติแยกต่างหาก
3. **Drain** หยุดรับงานใหม่ รอ in-flight เป็นศูนย์ ตรวจงานใน engine ซ้ำสองครั้งตาม guard เดิม ถ้า metrics หายหรือยังมีงานต้องหยุดขั้นตอนและอธิบายเหตุผล
4. **Stop service** ใช้คำสั่งเฉพาะบริการที่ผูกไว้ ยืนยัน service inactive, ไม่มี process ของบริการนั้นบนอุปกรณ์ และไม่มีการรับ traffic ก่อนแสดง Stopped ห้ามสรุปจาก VRAM ลดลงอย่างเดียว
5. **Restart** ทำ drain → ตรวจ idle → stop → start → verify → ขอเปิดรับงานอีกครั้ง คำสั่ง cancel ต้องบอกว่าขั้นใดเกิดขึ้นไปแล้ว
6. **Rollback** หลังเปิดรับงานให้ถอน traffic ก่อน ยืนยันว่าเส้นทางเดิมพร้อมแล้วค่อยคืนงาน การ rollback หลัง activate ในโค้ดเดิมเป็นการ drain บริการอาจยังรันอยู่ ห้ามสั่ง stop บริการภายนอกที่ Queen ไม่ได้เริ่มเอง

## 5. ทำให้ปุ่มสั่งเครื่องได้จริง

### 5.1 สถาปัตยกรรมที่เสนอ

```text
Browser → Queen Admin API → Infrastructure controller → SSH → approved service wrapper
                  │                   │                              │
                  │                   ├─ Fleet / Activation           ├─ systemd unit
                  │                   ├─ Operation journal            └─ model runtime
                  │                   └─ GPU + health + metrics probes
                  └─ Access control / audit / provider & alias mapping

Inference → Queen Gateway → Managed pool → Verified replica
```

เริ่มจาก SSH และ service manager ที่มีอยู่ในไซต์ เลือก systemd เป็นตัวอย่างอ้างอิงสำหรับ pilot บริการที่อยู่ใน container ให้ operator จัดการผ่าน unit หรือ wrapper เฉพาะที่ติดตั้งไว้แล้ว ไม่มี shell terminal หรือคำสั่งอิสระจากเว็บ ไม่เพิ่ม agent บังคับในรุ่นแรก

**แบ่งเจ้าของข้อมูลให้ชัด**

- Registry เก็บเครื่องที่ลงทะเบียนและหลักฐานการเชื่อมต่อ Fleet ถือสถานะการรับงานและ replica จริง ทั้งคู่ต้องอ้างถึง machine ID และ host identity เดียวกัน
- Operator เป็นผู้กำหนด profile และคำสั่งที่อนุญาต UI เลือกจากรายการนั้นและแสดงค่าอ่านอย่างเดียว การเพิ่มเครื่องผ่าน UI อย่างเดียวไม่ให้สิทธิ์รันโค้ด
- Controller ถือสถานะการทำงานจริงและเป็นผู้ตัดสินสิทธิ์การปฏิบัติการซ้ำอีกครั้งเมื่อรับคำสั่ง Gateway ทำหน้าที่ตรวจ Owner, audit, ผลกระทบและส่งต่อ
- Model alias, ราคา, สิทธิ์และงบอยู่ที่ Gateway ตามเดิม ไม่สร้างสำเนาใน Infrastructure

### 5.2 สิ่งที่ต้องติดตั้งและทดสอบบนเครื่องนำร่อง

| รายการ | สิ่งที่ต้องเตรียม | ตรวจผ่านเมื่อ |
|---|---|---|
| Host identity | SSH account จำกัดสิทธิ์, key ของ controller, pinned host key, IP และ port ที่อนุญาต | อ่านสถานะและเรียก wrapper ด้วยปลายทางเดียวกันได้ |
| Runtime | driver และ engine ที่ไซต์ยืนยันว่าใช้ได้กับ CPU architecture และ GPU รุ่นนั้น | ตรวจเวอร์ชันและรัน inference ตัวอย่างได้จากเครื่อง |
| Model | ไฟล์โมเดลและ revision ที่อนุมัติ สิทธิ์อ่าน พื้นที่ว่าง และ context limit | adapter ยืนยัน model ID และ runtime ยืนยัน revision |
| Service | unit ที่ผูกกับ profile, คำสั่ง start / stop / status แบบคงที่ | start ซ้ำไม่สร้าง process ซ้อน stop กระทบเฉพาะ unit เป้าหมาย |
| Device evidence | ตัวอ่านข้อมูลอุปกรณ์และ process ที่ผูกกับ unit หรือ container | เทียบอุปกรณ์ที่ร้องขอกับที่ runtime ใช้ได้ |
| Networking | Controller ไปถึง health, model list, metrics และ inference endpoint ได้ | ผ่านจาก controller จริง ไม่อาศัยผลจาก browser เพียงอย่างเดียว |

**ไฟล์ที่ต้องส่งมอบในช่วงพัฒนา** เสนอเพิ่ม `deploy/infrastructure/pilot/` ภายใต้ ant-queen แยกตัวอย่าง profile สำหรับ GB10 กับ discrete GPU, unit template, wrapper start/stop/status, ตัวตรวจ prerequisites แบบอ่านอย่างเดียว, วิธีติดตั้งและถอดออก, ตัวอย่าง output ที่ตัด secret แล้ว และชุดทดสอบใช้งานซ้ำได้ ทุกตัวอย่างต้องมีขั้นตรวจ config ก่อนนำไปใช้ ห้ามฝัง host, password หรือ token ของไซต์จริง

### 5.3 อุปกรณ์ที่เลือกต้องตรงกับเครื่องที่ใช้

| เครื่อง | ข้อมูลที่ UI ต้องแสดง | หลักฐานที่ต้องได้หลังเริ่ม |
|---|---|---|
| DGX Spark / GB10 | รุ่นเครื่อง, architecture, unified memory, หน่วยความจำที่ OS และบริการอื่นใช้, headroom | host identity + service identity + หลักฐาน runtime ใช้ accelerator และโมเดลที่ตรงกัน ห้ามนำยอด RAM กับ VRAM มาบวกซ้ำ |
| NVIDIA GPU แบบแยก | ชื่อ, UUID, PCI bus ID ถ้ามี, VRAM ต่อใบ, งานอื่นที่ใช้การ์ดนั้น | ผูก unit → process ของ runtime → UUID ที่ใช้งานจริง ตรวจว่าการ์ดอื่นไม่ได้ถูกเลือกโดยไม่ตั้งใจ |
| หลาย GPU ในเครื่องเดียว | ชุด UUID ที่ profile อนุญาตและจำนวนใบที่ต้องใช้ร่วมกัน | จองเป็นชุดและตรวจครบทุกใบ ถ้าทำไม่ได้ให้ปิดตัวเลือกหลายใบ |
| DGX รุ่นอื่น, MIG หรือหลายเครื่อง | แสดง inventory ตามที่อ่านได้และสถานะยังไม่ผ่านการรับรอง | ต้องมี adapter และผลทดสอบเฉพาะรุ่นก่อนเปิด control |

**เงื่อนไขสำคัญ** ตัวเลข GPU 0 บนหน้า telemetry อาจต่างจากลำดับอุปกรณ์ใน container ต้องผูกด้วยตัวตนที่คงที่และพิสูจน์ได้เมื่อเริ่มบริการ ถ้าตรวจ placement ไม่ได้ ให้แสดง Placement unverified และคง drained ห้ามแสดงว่าใช้ GPU ตามที่เลือกแล้ว

### 5.4 สัญญาระหว่าง UI กับ backend

ใช้เส้นทางเดิมใต้ `/admin/api/infrastructure` ก่อน เพิ่มข้อมูลเฉพาะที่ยังขาด ชื่อที่ติดคำว่า “เสนอ” ยังไม่มีในรุ่นปัจจุบัน

| งาน | เส้นทางหรือจุดพัฒนา | ผลลัพธ์ที่ UI ใช้ |
|---|---|---|
| ทดสอบและลงทะเบียนเครื่อง | `POST /node-registry/test`, `PUT /node-registry/{id}` | SSH, fingerprint, GPU ที่พบ, revision |
| ดูสิทธิ์ควบคุมรายเครื่อง | เสนอ `GET /nodes/{id}/capabilities` | ระดับ monitor / external / managed, profile, อุปกรณ์, action ที่ทำได้, เหตุผลและเวลาที่ตรวจ |
| วางแผน | ต่อเติม deployment wizard และ `POST /deployment-wizard/register` | revision, ตรวจความพร้อม, ระบุชัดว่าการ register ยังไม่เริ่มบริการ |
| เริ่มและตรวจ | `POST /activation/{id}/{action}` | start หรือ prepare → verify → activate ใช้ run ID เดิม |
| ดูแลบริการ | `POST /replicas/{id}/{action}` และ maintenance เดิม | drain, resume, stop, restart ภายใต้ guard ของ Fleet |
| ดูงานหลัง refresh | เสนอ `GET /operations/{operationId}` เชื่อมกับ Operations เดิม | phase, target, actor, เวลา, หลักฐาน, ขั้นตอนที่ทำต่อได้ |
| เปิดใช้งานจากแอป | `PUT /pool-providers/{name}` และ `POST /pool-model-aliases` | ใช้ mapping ที่มีอยู่ก่อน ส่งต่อไป Policy / Key / Playground เดิม |

ตัวอย่าง response ที่เสนอสำหรับเครื่องที่ตรวจพบแต่ยังจัดการไม่ได้

```json
{
  "node_id": "gpu-lab",
  "mode": "monitor",
  "revision": "example-r3",
  "actions": {
    "start": {
      "allowed": false,
      "reason": "profile_missing",
      "next": "view_profile_requirements"
    }
  }
}
```

**การติดตามคำสั่ง**

1. Gateway ตรวจ Owner และเขียน audit ก่อนส่งต่อ ตรวจว่าไม่มี direct provider ข้าม pool และปฏิเสธเมื่อหลักฐานที่จำเป็นขาดหาย
2. Controller ตรวจ revision, ความสดของข้อมูล, สิทธิ์ของ profile และ capacity ซ้ำ ล็อกที่ service และชุดอุปกรณ์ ป้องกัน operator สองคนเริ่มงานชนกัน รวมถึงงาน autoscaling และ maintenance
3. บันทึก operation ID, idempotency key, actor, action, resource, revision และเวลาลง journal ที่ทนต่อ restart ก่อน dispatch ใช้ที่เก็บถาวรของ controller ที่แยกสิทธิ์จากเว็บ ไม่เก็บ secret, prompt หรือคำสั่งดิบ
4. ส่งคำสั่งตาม profile ที่เลือกเพียงครั้งเดียว ส่งผล Accepted กลับพร้อม ID กดซ้ำด้วย key และ payload เดิมต้องได้ ID เดิม ถ้า payload ต่างให้ปฏิเสธ
5. เมื่อ SSH timeout หลังส่งคำสั่ง ให้แสดง Unknown และตรวจ service, process, endpoint และ GPU ซ้ำ ห้ามสั่ง start หรือ stop ซ้ำอัตโนมัติ ถ้าหลักฐานไม่พอต้องให้ operator ตรวจ
6. หลัง controller restart ให้โหลด journal เทียบกับสถานะจริง คง traffic ปิดจนยืนยันได้ ห้ามกู้สถานะ Serving จากข้อมูลเก่าเพียงอย่างเดียว
7. แยกเวลารอ SSH ออกจากเวลาโหลดโมเดล ใช้ timeout ตาม profile ที่ทดสอบแล้ว ตรวจว่าการเรียก script เสร็จไม่ได้หมายความว่าโมเดลพร้อม

### 5.5 ข้อความที่ช่วยให้ผู้ใช้ไปต่อได้

| สาเหตุ | สิ่งที่แสดง | ปุ่มถัดไป |
|---|---|---|
| ไม่มี profile | “ดู GPU ได้แล้ว เครื่องนี้ยังไม่ได้ผูกบริการที่อนุญาตให้เริ่ม” | View requirements |
| เครื่องเปลี่ยน fingerprint | “ตัวตนเครื่องเปลี่ยน ยืนยันกับผู้ดูแลก่อนเชื่อมต่ออีกครั้ง” | Review identity |
| GPU มีงานอื่น | “อุปกรณ์ที่เลือกกำลังถูกใช้งาน ไม่มีการหยุดงานเดิม” | Choose another profile |
| เริ่มแล้วแต่ model ID ผิด | “พบโมเดลคนละตัว ระบบยังปิดรับงาน” | Compare expected / actual |
| ข้อมูล idle ไม่ครบ | “ยังยืนยันไม่ได้ว่า engine ว่าง จึงยังหยุดไม่ได้” | Check metrics |
| คำสั่งขาดการติดต่อ | “อาจเริ่มบริการแล้ว กำลังตรวจสถานะล่าสุด” | Recheck status |
| ไม่มีเครื่องสำรอง | “หยุดเครื่องนี้แล้ว pool จะไม่มีปลายทางรับงาน” | Review capacity |

## 6. ลำดับพัฒนาและเกณฑ์ส่งต่อ

| ระยะ | งานที่ทำ | เกณฑ์ผ่านก่อนขึ้นระยะถัดไป |
|---|---|---|
| P0 · พิสูจน์เส้นทางสั่งงาน | เก็บ inventory แบบอ่านอย่างเดียวบนเครื่องทดสอบ ตรวจ hardware, service, profile, SSH, พอร์ต, รุ่น engine, ชุด metrics และ rollback | มีตารางความสามารถรายเครื่อง พร้อมบอกสิ่งที่ขาดชัดเจน ไม่มีการเปลี่ยน production |
| P1 · Machines และสิทธิ์ | รวมข้อมูล Registry กับ Fleet, ทำ capabilities API, หน้า Machines และหน้ารายละเอียด เพิ่ม deep link เก่า | เครื่อง monitor-only ใช้ปุ่มควบคุมไม่ได้ทั้ง UI/API และพอร์ตที่ทดสอบตรงกับพอร์ตที่สั่งงาน |
| P2 · ควบคุมบริการจริง | ส่งมอบ pilot bundle, controller journal, guard, ป้องกันกดซ้ำ และตรวจ placement | สั่ง start → ตรวจ service → verify → drain → stop บนเครื่อง lab จริงได้ก่อนเปิด traffic |
| P3 · ส่งงานผ่าน Queen | รวม activation, pool provider, alias, impact, policy และ Playground เป็น flow เดียว | ทดสอบ prompt ถึง replica ที่เลือก มี request ID, attempt, service และ device evidence ที่ตรงกัน |
| P4 · ทดสอบความผิดพลาดและย้ายเมนู | ซ้อมตัดการเชื่อมต่อ, cooldown, recovery, rollback และทดสอบ UI มือถือกับผู้ดูแลจริง | ผ่านรายการทดสอบด้านล่าง ทีมปฏิบัติการกู้คืนได้ด้วย runbook แล้วจึงเปลี่ยนหน้าเริ่มต้น |

**PR แรกที่แนะนำ** ทำ P0 และส่วนอ่านอย่างเดียวของ P1 ใน [Controller](../internal/infrastructure/replicas.go), [Node registry](../internal/infrastructure/node_registry.go), [Admin API](../internal/transport/http/infrastructure.go), [Machines data](../web/src/components/machines-data.ts), [Node card](../web/src/components/node-card.tsx) และ [Infrastructure navigation](../web/src/components/infrastructure.tsx) เพิ่ม fixture สำหรับ monitor-only, managed, external, stale และ disconnected ทดสอบโดยไม่เปิดคำสั่งเขียนใหม่

## 7. เกณฑ์รับงานบนฮาร์ดแวร์จริง

| ID | การทดสอบ | หลักฐานที่ต้องเก็บ |
|---|---|---|
| H01 | ลงทะเบียนเครื่อง monitor-only, ทดลอง role ที่ไม่มีสิทธิ์ และตรวจ host key ผิด | เหตุผลใน UI, API ปฏิเสธ, ไม่มีการสั่ง service |
| H02 | ทดสอบ SSH พอร์ตมาตรฐานและพอร์ตที่ไซต์ใช้จริง รวมกรณี non-default | machine ID, fingerprint reference, port และผลตรวจปลายทางที่ตรงกัน |
| H03 | กด Start สองครั้ง เปิดจากสองเบราว์เซอร์ และทดสอบชนกับงานอัตโนมัติ | หนึ่ง operation ที่มีผลจริงและหนึ่ง service instance |
| H04 | เริ่ม profile บน GB10 และ discrete GPU แยกกัน ตรวจอุปกรณ์ผิดตัวและโมเดลผิด revision | service ID, process, ข้อมูลอุปกรณ์ก่อนและหลัง, model ID, smoke result กรณีผิดต้องไม่รับ traffic |
| H05 | เปิด traffic แล้วส่งแชตแบบปกติและ stream ผ่าน alias ทดสอบ | request ID → attempt → pool → replica → operation ID ที่ตรวจย้อนกลับได้ เพิ่ม correlation หากยังขาด |
| H06 | Drain ระหว่าง stream แล้วขอ stop ขณะยังมีงาน ทดลอง metrics หาย | งานเดิมจบได้ ไม่มีงานใหม่เข้า ไม่มี stop ขณะ busy หรือ unknown |
| H07 | SSH หลุดหลังส่งคำสั่งและ restart controller ระหว่างโหลด | ไม่มีคำสั่งซ้ำ สถานะ Unknown จนยืนยันได้ เปิดหน้าใหม่แล้วยังติดตามงานเดิมได้ |
| H08 | ปิดบริการบนเครื่องสำรอง ทดสอบ rollback หลัง activate และยกเลิก prepare บริการภายนอก | เส้นทางเดิมกลับมารับงานได้ บริการภายนอกไม่ถูกหยุด เครื่องอื่นไม่ถูกกระทบ |
| H09 | ตรวจ endpoint ตรงที่อาจข้าม pool และหยุด replica ตัวสุดท้าย | ระบบแจ้งผลกระทบและบล็อกก่อนส่งคำสั่งที่ไม่ปลอดภัย |
| U01 | ให้ IT Admin ทำตั้งแต่เลือกเครื่องจนถึง Playground โดยไม่ใช้ terminal หลัง operator เตรียมเครื่อง | บันทึกเวลา จำนวนคลิก จุดที่ต้องขอความช่วยเหลือ และผลบน desktop / มือถือ |

เก็บผลทดสอบแยกตามรุ่นเครื่องและ engine โดยระบุวันทดสอบ รุ่น software และ profile revision ตัดข้อมูลส่วนตัวและ credential ออกจากหลักฐาน รายการที่ไม่มีเครื่องให้ทดสอบต้องเป็น **Not tested** ห้ามนับ mock หรือ browser fixture เป็นหลักฐานว่าเครื่องจริงผ่านแล้ว

## 8. แผนปล่อยใช้งานและย้อนกลับ

- เปิดหน้าใหม่แบบอ่านอย่างเดียวก่อน เทียบผลกับหน้าเดิม แล้วเปิด control ตามรายชื่อเครื่อง lab ที่ operator อนุญาต
- เริ่มจากหนึ่ง profile หนึ่งเครื่อง หนึ่ง pool ทดสอบที่ไม่มีลูกค้าจริง ใช้คีย์ทดสอบงบจำกัด ตรวจการใช้ GPU จากฝั่งเครื่องพร้อมกับผลที่ Queen แสดง
- รักษาหน้าเดิมระหว่าง pilot แต่บังคับ guard ชุดเดียวกันทุกเส้นทาง รวมถึง API ที่เรียกตรง ห้ามใช้ UI เก่าเป็นช่องทางข้าม guard
- ถ้าพบสั่งผิดเครื่อง ผิด GPU หลักฐานไม่ตรง หรือมีคำสั่งซ้ำ ให้ปิดการรับคำสั่งใหม่ คงงานที่กำลังทำใน journal ตรวจสถานะจริง และถอน traffic เฉพาะปลายทางที่ยืนยันว่าปลอดภัย
- หลังผ่าน pilot ให้เปิดทีละ pool พร้อม operator เฝ้าดู เตรียมวิธีคืน mapping และ config รุ่นก่อน การย้อน UI ต้องไม่หยุด service หรือเปิด traffic เอง

**สถานะก่อนเริ่ม** ยังไม่มีหลักฐาน hardware จากงานวางแผนนี้ ขั้นแรกของการพัฒนาคือตรวจ profile และความสามารถของเครื่องนำร่องแบบอ่านอย่างเดียว งาน Performance, Streaming Optimization และ Reliability ของ gateway อยู่ในแผนถัดไป
