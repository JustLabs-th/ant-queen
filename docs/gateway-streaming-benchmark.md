# Gateway streaming benchmark · 2026-12-23

## คำถามและขอบเขต

วัดเวลาจาก HTTP client ในเครื่องเดียวกันถึงเฟรมเนื้อหาแรกและจนอ่าน response จบ ใช้ [BenchmarkStreamBurst](../tests/integration/stream_perf_test.go) กับ Windows, Go 1.26.10, PostgreSQL 17 Alpine ใน Docker บน loopback, miniredis และ upstream จำลองแบบ OpenAI ส่ง 128 content frames ต่อด้วย usage และ `[DONE]` ในการเขียนครั้งเดียว ไม่มีเวลาประมวลผลของ GPU

แต่ละรอบส่งทีละคำขอ 15 ครั้ง ใช้ค่ามัธยฐานของค่าเฉลี่ย 3 รอบ เวลาจบรวม HTTP, gateway, การเขียน capture และการปิดบัญชีคำขอ ผลนี้ไม่ใช่ p50 หรือ p95 ของคำขอรายตัว

| ชุด | เวลาจบเฉลี่ยต่อรอบ (ms) | เวลาเนื้อหาแรกเฉลี่ยต่อรอบ (ms) | allocations ต่อคำขอ |
|---|---|---|---|
| ก่อนปรับ | 147.18 / 153.56 / 183.24 | 15.406 / 16.409 / 20.259 | 12736 / 12607 / 12605 |
| หลังปรับ | 33.40 / 36.41 / 35.26 | 11.238 / 11.964 / 11.872 | 7675 / 7555 / 7550 |

ค่ากลางเวลาจบลดประมาณ 77% เวลาถึงเนื้อหาแรกลดประมาณ 28% และจำนวน allocations ลดประมาณ 40% ตัวเลขขึ้นกับโหลดเครื่องและเวลา round trip ไป PostgreSQL โดยเฉพาะเวลาเนื้อหาแรก ไม่ได้วัด throughput สูงสุดหรือเปรียบเทียบกับผลิตภัณฑ์อื่น

## วิธีรันซ้ำ

ตั้ง TEST_DATABASE_URL ให้ชี้ PostgreSQL สำหรับทดสอบโดยเฉพาะที่สร้างและลบ schema ได้ รันจากโฟลเดอร์ ant-queen ใช้จำนวนรอบคงที่เพราะ fixture มี rate limit

```sh
go test ./tests/integration -run '^$' -bench '^BenchmarkStreamBurst$' -benchtime=15x -count=3 -benchmem
go test ./tests/integration -count=1 -run 'Test(BurstCaptureOrder|ParallelBurstIsolation|StreamCaptureFailureBeforeOutput|ResponsesInterruptedStream|AtomicBudgetAndSettlement|RetryIncompleteAndCancellation)'
go test ./internal/gateway ./internal/provider ./internal/responses ./internal/capture ./internal/store
```

ค่าก่อนปรับวัดใน working tree หลังงาน UX โดยเพิ่มเฉพาะ fixture กับ benchmark ในรอบนี้ ในการเทียบซ้ำให้ใช้ fixture เดียวกันกับโค้ดก่อนปรับและหลังปรับ ไม่มี commit ก่อนปรับแยกไว้

## สิ่งที่ต้องเฝ้าดู

- `gateway_time_to_first_write_seconds` รวม metadata ตามพฤติกรรมเดิม
- `gateway_time_to_first_output_seconds` จับ content หรือ tool delta แรกที่ flush ผ่านฝั่ง gateway ไม่รวมเวลาที่เหลือจน client ได้รับ
- `gateway_stream_capture_frames` จำนวนเฟรม upstream ต่อคำสั่งบันทึกที่สำเร็จ ค่าที่ใกล้ 1 เป็นไปได้เมื่อ upstream ทยอยส่งทีละเฟรม
- ส่งเฟรมแรกหลังบันทึกสำเร็จ รวมเฉพาะเฟรมที่อยู่ในบัฟเฟอร์แล้ว สูงสุด 16 เฟรมหรือ 64 KiB รวม upstream กับ client ต่อชุด เฟรมเดี่ยวขนาดใหญ่แยกบันทึกภายใต้เพดานเดิม 4 MiB ไม่มีการรอ timer หรือคิว background
- บันทึกก่อนเขียนให้ client เสมอ ข้อมูล client_response_event คือ payload ที่เตรียมส่ง ถ้า client หลุดระหว่างส่งจะมี payload ที่บันทึกแล้วแต่ client อาจไม่ได้รับครบ ให้ตรวจสถานะ incomplete ร่วมด้วย
- ทดสอบความถูกต้องพร้อมกัน 8 สตรีมแยกจาก benchmark เวลา ขั้นถัดไปวัด p95, p99, รอบันทึกฐานข้อมูลและอัตรายกเลิกด้วยรูปแบบการส่ง token ของเครื่องจริงก่อนตัดสินใจเรื่อง capacity
