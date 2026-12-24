# ant-queen เทียบกับ Bifrost · 23 ธันวาคม 2026

ผลล่าสุด [S4 ปิดยอดเบื้องหลัง](phase5-s4.md) · [Phase 5.5 งบเวลาและแนวทางทดลอง](phase55.md) · [Phase 5.4 เทียบคิวเดิมและใหม่ พร้อมตรวจยอดทุกครั้ง](phase54.md)

อ่าน [ผลวัดคิวและทดสอบ crash ใน Phase 5](phase5.md) หรือดู [ผลเทียบ Bifrost ใน Phase 4](phase4.md) หรือย้อนดู [Phase 3](phase3.md) และ [Phase 2](phase2.md)

## ข้อสรุป

ที่ 8 clients Bifrost รองรับ Chat ได้ 5.72 เท่าของ ant-queen และ Streaming 2.89 เท่า ภายใต้การตั้งค่าที่ทดสอบ ant-queen ใช้ RSS ของโปรเซส Gateway ต่ำกว่า แต่ยังต้องรวม PostgreSQL และ Redis ก่อนตัดสินต้นทุนทั้งระบบ

## ผลจากการรัน

8736 requests, 7536 upstream calls

| Mode | Clients | Gateway | Req/s | P50 ms | P95 ms | P99 ms | First output P95 ms | CPU ms/req | RSS MiB |
|---|---:|---|---:|---:|---:|---:|---:|---:|---:|
| chat | 1 | ant-queen | 114.11 | 8.38 | 10.10 | 13.05 | - | 2.03 | 37.18 |
| chat | 1 | Bifrost | 994.57 | 0.99 | 1.15 | 1.30 | - | 0.70 | 215.55 |
| chat | 8 | ant-queen | 372.69 | 20.38 | 28.20 | 43.98 | - | 1.80 | 37.50 |
| chat | 8 | Bifrost | 2131.02 | 3.19 | 6.28 | 7.63 | - | 0.78 | 219.41 |
| stream | 1 | ant-queen | 79.07 | 12.71 | 14.08 | 15.12 | 9.13 | 3.05 | 37.92 |
| stream | 1 | Bifrost | 425.73 | 2.14 | 3.19 | 4.47 | 2.58 | 2.34 | 207.77 |
| stream | 8 | ant-queen | 297.44 | 25.88 | 34.24 | 44.21 | 25.74 | 2.77 | 38.05 |
| stream | 8 | Bifrost | 858.25 | 8.76 | 14.56 | 16.77 | 12.91 | 1.93 | 231.86 |
| miss | 8 | ant-queen | 356.62 | 21.69 | 30.55 | 49.92 | - | 1.85 | 37.39 |
| hit | 8 | ant-queen | 440.48 | 17.91 | 24.74 | 26.62 | - | 1.27 | 38.02 |

ตัวเลขแต่ละช่องคือค่ามัธยฐานของสถิติจาก 3 รอบ คำนวณ percentile จากคำขอในแต่ละรอบด้วย nearest rank แล้วจึงหามัธยฐานอีกครั้ง ดู [ผลดิบรายรอบ](results.jsonl)

- Chat และ Stream วัดโดยส่งทุกคำขอไปที่ mock และตรวจจำนวนครั้งที่ mock ได้รับจริง
- Miss และ Hit วัดเฉพาะแคชของ ant-queen ที่เปิดด้วย header แยกจากการเปรียบเทียบข้างต้น Miss ใช้ข้อความต่างกันต่อคำขอ Hit ใช้ข้อความเดียวกันหลังเตรียมแคช ผลรวม 1,200 hits ไม่เรียก mock เพิ่ม
- ตัววัด First output เริ่มก่อนส่ง HTTP request จนอ่าน JSON ที่มีเนื้อหาแรก ไม่รวมเฟรมที่มีเฉพาะ role เวลาจบรวมการอ่านและแปลง JSON ที่ client
- CPU วัดผลต่างเวลา user + system ของ PID 1 จาก Linux procfs ที่ 100 ticks/s หารด้วยจำนวนคำขอ รวมงานเบื้องหลังในช่วงวัด RSS เป็น snapshot หลังจบรอบจากจำนวนเพจขนาด 4 KiB ไม่ใช่ค่าสูงสุด ทั้งสองค่าไม่นับบริการแยก
- ตรวจทุกคำตอบว่ามี HTTP 200 เนื้อหาตรงกับต้นฉบับ และมี [DONE] สำหรับ stream การวัดหยุดทันทีเมื่อพบข้อผิดพลาด

## วิธีทดสอบและข้อจำกัด

- ใช้ working tree ของ ant-queen บนฐาน commit 4e61ebd รวมการเปลี่ยนแปลงที่ยังไม่ได้ commit, Go 1.26.10, linux/amd64, CGO ปิด เทียบกับ maximhq/bifrost:v2.3.2 (image ID f5b18826349f) ทั้งคู่จำกัด 2 CPU และ RAM 1 GiB ต่อ container บน Docker เครื่องเดียวกัน
- ant-queen ใช้ API key พร้อม PostgreSQL 17, Redis 7, การจองงบ การบันทึก payload และการปิดบัญชีตามโค้ดจริง Bifrost ใช้ Virtual Key และการตั้งค่าพื้นฐานของ image งานด้านการเก็บข้อมูลและความคงทนของข้อมูลอาจต่างกัน ผลนี้จึงเปรียบเทียบการตั้งค่าที่รันจริงเท่านั้น
- ใช้ Python 3.12 client และ mock แยก container จาก gateway ทั้งสอง ทดสอบทีละ gateway สลับลำดับในรอบที่สอง ใช้ HTTP/1.1 keep-alive แบบ closed loop 128 คำขอต่อรอบที่ 1 client และ 400 ที่ 8 clients หลัง warm-up ที่ไม่นับในผล
- ใช้ชื่อโมเดล gpt-4o-mini เป็นตัวระบุเท่านั้น mock ตอบข้อความสั้นทันทีหรือส่ง SSE 32 เฟรมเนื้อหาในครั้งเดียว ไม่มี GPU, TLS หรือเวลาสร้าง token จริง จำนวน client และขนาดตัวอย่างจำกัด ห้ามนำไปตีความเป็นเพดาน throughput หรือ latency ของ production
- ค่าใช้จ่ายและความหน่วงของการบันทึกแต่ละขั้นยังไม่ได้แยกวัด ควรเก็บเวลาแยกรายขั้นใน Gateway.chat โดยเริ่มจาก StartRecording, Quota.Acquire, Reserve, CaptureEvents, FinishAttempt และ Finish แล้วเทียบซ้ำโดยคงการตรวจสิทธิ์และการบันทึกครบถ้วน

## รันซ้ำ

ใช้ Docker Linux containers, Python 3.12 และ Go 1.26.10 จากโฟลเดอร์ ant-queen ใช้ทีละหนึ่งชุดทดสอบ เก็บสำเนา results.jsonl ก่อนรันหากต้องการรักษาผลเดิม

```sh
python bench/gateway/run.py --smoke
python bench/gateway/run.py
python bench/gateway/summarize.py
```

สคริปต์สร้างเครือข่ายภายในและ container ชั่วคราว ใช้ข้อมูลจำลองเท่านั้น ไม่มีการเปิดพอร์ตบน host โดย Bifrost เชื่อมต่อ bridge ชั่วคราวเพื่อโหลดข้อมูลราคาตอนเริ่มต้นและถอดออกก่อนส่ง traffic ทดสอบ จึงต้องมีอินเทอร์เน็ตตอนเริ่มระบบ การตั้งค่า trust ใน PostgreSQL และการอนุญาต provider ภายในมีไว้สำหรับชุดทดสอบแยกนี้เท่านั้น
