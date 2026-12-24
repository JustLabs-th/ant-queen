# Phase 5.1–5.3 · 24 ธันวาคม 2026

รันจาก ant-queen บน Docker ด้วย mock เดิม 8 clients คีย์เดียว ปิด response cache เฉพาะ ant-queen กับ mock โดยตรง ไม่มี Bifrost ในรอบนี้

| วิธีวัด | Chat req/s | Streaming req/s | หลักฐาน |
|---|---:|---:|---|
| ปกติ 400 คำขอต่อรอบ × 3 | 583 / 722 / 682 | 568 / 589 / 557 | [ข้อมูลปกติ](phase5-20261224-085006-aq-5b81e9d822.jsonl) |
| แยก COMMIT × 3 | 773 / 863 / 818 | 575 / 578 / 569 | [ข้อมูลวินิจฉัย](phase5-20261224-084938-aq-093fee082a.jsonl) |
| ปกติ 15 วินาทีต่อโหมด | 913.90 | 550.43 | [ข้อมูลจับเวลา](phase5-20261224-085106-aq-2800ca2ac0.jsonl) |
| ยิงตรงเข้า mock 15 วินาทีต่อโหมด | 4,234.16 | 2,451.88 | [ข้อมูลจับเวลา](phase5-20261224-085106-aq-2800ca2ac0.jsonl) |

## 5.1 เวลาที่ใช้ในคิวบัญชี

[billing_batch.go](../../internal/store/billing_batch.go) ส่ง histogram ชื่อ gateway_billing_seconds แยกด้วย stage และ gateway_billing_batch_size โดยไม่ใส่รหัสคำขอหรือคีย์ใน label ตัวรันหาค่าเฉลี่ยต่อรอบจากผลต่าง sum และ count ก่อนกับหลังโหลด

| รอบจับเวลา | คิว ms/รายการที่ส่งต่อ | รายการ/transaction | Acquire ms/transaction | SQL รวม commit ms/transaction |
|---|---:|---:|---:|---:|
| Chat | 0.783 | 3.13 | 0.0010 | 1.629 |
| Streaming | 1.091 | 2.53 | 0.0011 | 2.143 |

ค่า acquire รวมเวลาขอ connection จาก pool ส่วน queue เริ่มก่อนล็อกคิวจนเลือกเข้ากลุ่ม ไม่รวมรายการที่ยกเลิกก่อนส่งและงานที่ข้ามคิว โหมดปกติ pgx ใช้ implicit commit จึงรายงาน sql_commit รวม ส่วนโหมดวินิจฉัยใช้ ANT_BENCH_EXPLICIT_COMMIT=1 ใน container ทดสอบเพื่อวัด BEGIN, SQL และ COMMIT แยกกัน รวมเวลาสื่อสารกับ DB ด้วย

COMMIT เฉลี่ยรายรอบของ Chat เท่ากับ 0.657 / 0.692 / 0.656 ms และ Streaming 0.926 / 0.885 / 0.935 ms การแยก transaction เพิ่มรอบสื่อสารและเปลี่ยนขนาดกลุ่ม จึงใช้ตัวเลขนี้วิเคราะห์ต้นทุนเท่านั้น ความผันผวนระหว่างรอบสั้นสูง งาน 5.4 ควรทดลองเทียบแบบสลับลำดับบนเครื่องเดิมก่อนสรุปผล

## 5.2 วิธีวัดซ้ำ

```powershell
python bench/gateway/run.py --phase5
python bench/gateway/run.py --phase5 --explicit-commit
python bench/gateway/run.py --phase5 --seconds 15
python bench/gateway/run.py --phase5 --seconds 600
```

แต่ละรอบสร้าง phase5-วันเวลา-รหัสสุ่ม.jsonl แบบห้ามทับไฟล์เดิม รัน mock แล้วจึงรัน gateway ทั้ง Chat และ Streaming เวลาที่ระบุใช้ต่อกรณี ดังนั้น 600 วินาทีใช้ประมาณ 40 นาทีรวม 4 กรณี บวกเวลาเริ่มและล้างระบบ รองรับ 1–600 วินาที เก็บ latency ในหน่วยความจำและเก็บ audit ใน PostgreSQL ชั่วคราว ควรตรวจพื้นที่ก่อนรันยาว

รอบนี้ทดสอบตัวจับเวลา 15 วินาที มี Chat ผ่าน gateway 13,713 ครั้งและ Streaming 8,262 ครั้ง ตรวจ HTTP 200 เนื้อหา DONE สำหรับ SSE และจำนวน upstream ตัวรันหยุดเมื่อพบข้อผิดพลาด ไฟล์ที่ไม่ครบทุกกรณีใช้ประกาศผลไม่ได้ ยังไม่ได้รัน 600 วินาทีหรือตรวจยอดหลัง drain ตามเกณฑ์ 9.3

[Admin](../../internal/transport/http/admin.go) จำกัดคีย์แบบกำหนด RPM โดยตรงที่ 100,000 ต่อนาที คีย์ benchmark จึงรองรับเฉลี่ยระยะยาวราว 1,667 req/s การยืนยัน 3,000 req/s ต้องรองรับอย่างน้อย 180,000 RPM บวกเผื่อ warm-up ให้ทบทวนข้อจำกัดและทดสอบ 429 ก่อนเปลี่ยนเกณฑ์ โดยคง quota และคีย์เดียว

## 5.3 พฤติกรรมเมื่อหยุดกะทันหัน

[TestAdmissionCrash](../../tests/integration/admission_crash_test.go) ใช้ subprocess เรียก Store กับ PostgreSQL จริงและ mock HTTP ของ fixture แล้วออกโดยไม่เรียก Finish ใช้ฐานทดสอบแยกเท่านั้น กรณีระหว่างจอง trigger จะตัด session ของตัวเองหลัง INSERT ภายใน transaction

| จุดหยุด | หลักฐานที่ตรวจพบ | ผลกู้คืน |
|---|---|---|
| หลังตรวจคีย์ ก่อน admission | ไม่มี request หรือ event | ยังมีช่องว่าง audit ก่อน admission |
| ระหว่างจอง | transaction ย้อนกลับ ไม่มี request, event, reservation, attempt หรือยอดค้าง | ไม่มีการ dispatch |
| commit แล้ว ก่อนส่ง | client_request, client_request_metadata, upstream_request | ไม่มีการเรียก provider แต่คิดเต็มยอดจอง |
| ได้ HTTP 200 แล้ว ก่อนเก็บคำตอบ | สาม event เดียวกัน | เรียก provider ครั้งเดียว คิดเต็มยอดจอง |

สองกรณีหลังจำลองหมดเวลาค้างแล้วเรียก Worker.Tick สองครั้ง ตรวจสถานะ interrupted, estimated_unknown, ledger หนึ่งรายการ ยอดจองคงเหลือศูนย์ และยอดใช้ 1,000 microUSD ตามยอดจอง การเก็บ upstream_request ยืนยันเพียงว่าพร้อมส่ง จึงต้องออกแบบการแยกผลที่ยืนยันว่าไม่ได้ส่งออกจากผลที่ยังไม่ทราบใน 8.1 ก่อนเปลี่ยนการคิดเงิน

ทดสอบซ้ำด้วย `go test ./tests/integration -run '^TestAdmissionCrash$' -count=1 -v` โดยตั้ง TEST_DATABASE_URL ไปที่ PostgreSQL ทดสอบ ชุด integration เต็มผ่าน 129 รายการ ข้าม browser fixture และ worker binary
