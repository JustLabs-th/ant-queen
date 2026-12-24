# Phase 3 · 24 ธันวาคม 2026

ค่ามัธยฐานจาก 3 รอบ รอบละ 400 คำขอต่อกรณีที่ 8 clients ใช้คีย์เดียว ปิด cache ใช้ mock upstream ภายใน Docker เก็บ audit เข้ารหัส ตรวจ policy และคิดยอดตามปกติ

| ตัววัด | Phase 2 | Phase 3 | เป้า | Bifrost v2.3.2 รอบเดียวกัน |
|---|---:|---:|---:|---:|
| Chat req/s | 524.59 | 784.74 | ≥1,000 | 2,429.16 |
| Streaming req/s | 382.62 | 535.21 | ≥600 | 861.03 |
| Chat P95 ms | 24.08 | 16.22 | <15 | 5.53 |
| Streaming P95 ms | 38.07 | 27.39 | — | 14.27 |
| First output P95 ms | 28.28 | 22.68 | — | 12.53 |

[ผลดิบ](results-phase3.jsonl) รวม 8,736 คำขอและ 7,536 upstream calls รวมกรณี cache hit แยก 1,200 คำขอ Chat ที่ 8 clients แกว่งประมาณ 564–860 req/s ควรวัดระยะยาวก่อนประเมินกำลังรองรับจริง ตัวเลขนี้วัด gateway กับ upstream จำลองที่ส่งหลายเฟรมพร้อมกัน ประสิทธิภาพเมื่อใช้ GPU จริงขึ้นกับโมเดลและจังหวะส่ง token ด้วย การตั้งค่า audit และ billing ของสองระบบต่างกัน

## สิ่งที่เปลี่ยนและจุดที่ยังช้า

รวมการจองงบกับการเก็บคำขอแรกที่จะส่งออก รวมการปิด attempt กับการคิดยอด และให้รายการของคีย์เดียวกันที่รออยู่ใช้ transaction ร่วมกันได้สูงสุด 16 รายการ ทุกคำขอยังรอผล commit ก่อนดำเนินต่อ รวมเฟรม SSE ที่อ่านมาแล้วและส่งก่อนรออ่านข้อมูลชุดใหม่

[โปรไฟล์คีย์เดียว](single-phase3.jsonl) ให้ค่ามัธยฐานของเวลาเฉลี่ยต่อรอบสำหรับ Chat ที่การจอง 3.17 ms และปิดยอด 2.89 ms ส่วน Streaming ใช้ 4.48 ms เก็บเฟรม [แยก 8 คีย์](multi-phase3.jsonl) ได้ Chat ประมาณ 1,087 และ Streaming 516 req/s จึงควรทดลองลดจำนวน commit ก่อน dispatch และวัดต้นทุนเขียน capture_events ต่อเฟรมแยกกัน [การทดลอง open_datasync](single-datasync-phase3.jsonl) ยังต่ำกว่าเป้าและไม่ได้เปลี่ยนค่าเริ่มต้น

## รันซ้ำจาก ant-queen

```powershell
python bench/gateway/run.py --phase3
python bench/gateway/summarize.py --phase3
python bench/gateway/run.py --phase3 --profile
python bench/gateway/run.py --phase3 --multi
python bench/gateway/run.py --phase3 --profile --datasync
```
