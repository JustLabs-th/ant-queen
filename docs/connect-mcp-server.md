# คู่มือเชื่อม MCP server ของคุณเข้ากับ Ant Queen

สำหรับผู้พัฒนาระบบภายนอกที่ต้องการให้ agent ซึ่งทำงานผ่าน Ant Queen เรียกใช้ tools ในระบบของตน

Ant Queen (ต่อไปเรียก Queen) เป็น gateway กลาง คุณเปิด MCP server ไว้ที่ URL ของคุณ แล้ว Queen จะเรียก tools แทน agent
โดย agent ไม่เห็น URL และ credential ของคุณ

```
agent ──► Queen (ตรวจสิทธิ์, จำกัดอัตรา, บันทึก) ──https──► MCP server ของคุณ ──► ระบบของคุณ
```

คุณเป็นผู้เลือกว่าจะเปิด tool ใด ส่วนผู้ดูแล Queen เป็นผู้เลือกว่าใครเรียกได้

## 1. ขั้นตอนโดยย่อ

1. ทำ MCP server ตามข้อกำหนดในหัวข้อ 2 (มีตัวอย่างในหัวข้อ 3)
2. ทดสอบด้วยคำสั่งในหัวข้อ 4
3. ส่งข้อมูลในหัวข้อ 7 ให้ผู้ดูแล Queen
4. ผู้ดูแลเพิ่ม server ของคุณเป็น Connector ให้สิทธิ์ผู้ใช้ แล้วทดสอบเรียกร่วมกัน

## 2. ข้อกำหนด

### การเชื่อมต่อ

| เรื่อง | ข้อกำหนด |
|---|---|
| Transport | MCP แบบ **Streamable HTTP** ใช้ stdio ไม่ได้ |
| URL | `https://` เท่านั้น ห้ามใส่ credential หรือ `#fragment` ใน URL |
| ใบรับรอง TLS | ออกโดย CA ที่เชื่อถือได้ทั่วไป ถ้าใช้ CA ภายในองค์กร แจ้งผู้ดูแล Queen ก่อน |
| Redirect | Queen ไม่ตาม redirect ให้ส่ง URL ปลายทางจริง รวมถึง `/` ท้าย URL ให้ตรง |
| เครือข่าย | Queen ต้องเข้าถึง URL ได้โดยตรง ที่อยู่ภายใน (เช่น `10.x`, `192.168.x`) ถูกปฏิเสธจนกว่าผู้ดูแล Queen จะอนุญาตช่วง IP นั้น |
| รูปแบบคำตอบ | `application/json` หรือ `text/event-stream` |
| เวลา | แต่ละคำขอ HTTP ต้องตอบจบภายใน **30 วินาที** (ค่าเริ่มต้น) |
| ขนาด | คำตอบแต่ละครั้งไม่เกิน **1 MiB** (ค่าเริ่มต้น) |

### ลำดับคำขอที่ Queen ส่ง

Queen เปิดการเชื่อมต่อ MCP ใหม่**ทุกครั้ง**ที่เรียก tool:

```
POST initialize                 (protocolVersion 2025-06-18)
POST notifications/initialized  ตอบ 2xx เช่น 202
POST tools/list หรือ tools/call
DELETE                          เฉพาะเมื่อคุณส่ง Mcp-Session-Id มา
```

- **อย่าเก็บสถานะข้ามการเรียกไว้ใน MCP session** ถ้างานมีหลายขั้น ให้ tool แรกคืน ID แล้วให้ tool ถัดไปรับ ID นั้น
- Queen จำรายการ tools ไว้ประมาณ 1 นาที tool ที่เพิ่มหรือแก้จึงอาจไม่ขึ้นทันที
- Queen ใช้เฉพาะ **tools** ไม่ใช้ resources, prompts, sampling หรือ elicitation

### Tools

- agent เห็นชื่อเป็น `<connector>__<tool>` เช่น `shop__get_order` ใช้เฉพาะ `A-Z a-z 0-9 _ -` อักขระอื่นจะถูกเปลี่ยนเป็น `_`
  และควรให้ชื่อรวมไม่เกิน 64 ตัวอักษร เพราะ API ของโมเดลหลายเจ้าจำกัดไว้เท่านี้
- เขียน `description` ให้ชัดว่า tool ทำอะไรและควรใช้เมื่อใด โมเดลเลือก tool จากข้อความนี้
- กำหนด `inputSchema` ให้แคบ ระบุชนิด ค่าที่รับได้ และฟิลด์ที่บังคับ
- คืนเฉพาะข้อมูลที่ต้องใช้ รายการยาวควรแบ่งหน้า
- งานที่นานกว่า 30 วินาที ให้แยกเป็น tool เริ่มงาน (คืน ID) กับ tool ดูสถานะ

### การตอบข้อผิดพลาด

| กรณี | ควรตอบ | agent เห็น |
|---|---|---|
| ทำงานไม่สำเร็จด้วยเหตุผลทางธุรกิจ เช่น ไม่พบคำสั่งซื้อ | ผลลัพธ์ปกติที่มี `isError: true` | ข้อความของคุณ |
| คำขอผิดรูปแบบ | JSON-RPC `error` | ข้อความของคุณ พร้อมแจ้งว่าถูกปฏิเสธ |
| HTTP 4xx/5xx, หมดเวลา หรือคำตอบใหญ่เกิน | | "did not answer. Try again later." เท่านั้น |

ข้อความเหล่านี้ส่งถึงโมเดลและผู้ใช้ จึงห้ามใส่ stack trace, SQL หรือความลับ

## 3. ตัวอย่าง (Python)

ตัวอย่างนี้ใช้ token ร่วมหนึ่งตัวและเปิด tool สำหรับอ่านหนึ่งตัว

```
pip install "mcp==1.27.0" uvicorn
```

`server.py`:

```python
import hmac
import os

import uvicorn
from mcp.server.fastmcp import FastMCP
from mcp.server.fastmcp.exceptions import ToolError
from mcp.server.transport_security import TransportSecuritySettings
from mcp.types import ToolAnnotations
from starlette.responses import JSONResponse

TOKEN = os.environ["MCP_TOKEN"]
# ชื่อ host ใน URL ที่ส่งให้ Queen ถ้าไม่ตรง server จะตอบ 421
PUBLIC_HOST = os.environ["MCP_PUBLIC_HOST"]

mcp = FastMCP(
    "shop",
    stateless_http=True,
    json_response=True,
    transport_security=TransportSecuritySettings(allowed_hosts=[PUBLIC_HOST]),
)

# แทนที่ด้วยการเรียกระบบจริงของคุณ
ORDERS = {"A-1001": {"order_id": "A-1001", "status": "shipped", "total": 1290.0}}


@mcp.tool(annotations=ToolAnnotations(readOnlyHint=True))
def get_order(order_id: str) -> dict:
    """ดูสถานะและยอดรวมของคำสั่งซื้อหนึ่งรายการ จากเลขที่คำสั่งซื้อ เช่น A-1001"""
    order = ORDERS.get(order_id)
    if order is None:
        raise ToolError(f"ไม่พบคำสั่งซื้อ {order_id}")
    return order


class RequireToken:
    """ปฏิเสธคำขอ HTTP ที่ไม่มี token ก่อนถึง MCP"""

    def __init__(self, app):
        self.app = app

    async def __call__(self, scope, receive, send):
        if scope["type"] == "http":
            sent = dict(scope["headers"]).get(b"authorization", b"")
            if not hmac.compare_digest(sent, f"Bearer {TOKEN}".encode()):
                await JSONResponse({"error": "unauthorized"}, status_code=401)(scope, receive, send)
                return
        await self.app(scope, receive, send)


if __name__ == "__main__":
    uvicorn.run(RequireToken(mcp.streamable_http_app()), host="127.0.0.1", port=8000)
```

สร้าง token แบบสุ่มด้วย `openssl rand -hex 32` แล้วตั้งค่าก่อนรัน:

```bash
export MCP_TOKEN="<token ที่สร้าง>"
export MCP_PUBLIC_HOST="tools.example.com"
python server.py
```

ตัวอย่างฟังที่ `127.0.0.1:8000` ให้วาง reverse proxy (เช่น Nginx หรือ Caddy) ไว้ด้านหน้าเพื่อทำ https
และส่ง header `Host` เดิมต่อมาด้วย URL ที่ได้คือ `https://tools.example.com/mcp`

## 4. ทดสอบก่อนส่งให้เรา

รันจากเครื่องที่อยู่**นอก**เครือข่ายของคุณ:

```bash
export MCP_URL="https://tools.example.com/mcp"
export MCP_TOKEN="<token>"

call() {
  curl -sS -w '\nHTTP %{http_code}\n' "$MCP_URL" \
    -H "Authorization: Bearer ${2-$MCP_TOKEN}" \
    -H "Content-Type: application/json" \
    -H "Accept: application/json, text/event-stream" \
    -d "$1"
}

# 1) token ผิด: ต้องได้ HTTP 401
call '{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}' wrong-token

# 2) เริ่มการเชื่อมต่อ: ต้องได้ HTTP 200 และมี "result"
call '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}'

# 3) รายการ tools: ต้องเห็นเฉพาะ tool ที่ตั้งใจเปิด
call '{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}'

# 4) เรียก tool: เปลี่ยนชื่อและ arguments เป็นของคุณ
call '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_order","arguments":{"order_id":"A-1001"}}}'
```

ถ้า server ของคุณใช้ session ให้นำค่า `Mcp-Session-Id` จาก header ของคำตอบข้อ 2 ไปใส่ในข้อ 3 และ 4 ด้วย
และส่ง `notifications/initialized` ก่อนข้อ 3 ตัวอย่างในหัวข้อ 3 ไม่ใช้ session จึงไม่ต้องทำ

## 5. เลือกวิธียืนยันตัวตน

| | Token ร่วม | บัญชีรายคน (OAuth) |
|---|---|---|
| ระบบคุณเห็นผู้เรียกเป็น | Queen บัญชีเดียว | ผู้ใช้แต่ละคน |
| สิทธิ์ในระบบคุณ | เท่ากันทุกคนตามสิทธิ์ของ token | ตามสิทธิ์ของแต่ละคน |
| เหมาะกับ | ข้อมูลที่ทุกคนซึ่งได้รับอนุญาตเห็นได้เหมือนกัน | ข้อมูลหรือการกระทำที่สิทธิ์ต่างกันรายคน |
| คุณต้องมี | Token หนึ่งตัว | OpenID Connect provider |

### Token ร่วม

Queen ส่ง `Authorization: Bearer <token>` หรือส่ง token ตรง ๆ ใน header ที่คุณกำหนด เช่น `X-API-Key`
Queen **ไม่ส่ง**ข้อมูลว่าผู้ใช้คนใดเป็นผู้เรียก ถ้าระบบของคุณต้องรู้ตัวบุคคล ให้ใช้แบบรายคน

### บัญชีรายคน

ผู้ใช้เชื่อมบัญชีของตนครั้งแรกผ่านเบราว์เซอร์ จากนั้น Queen ส่ง access token ของคนนั้นเป็น `Authorization: Bearer`

- Provider ต้องมี `<issuer>/.well-known/openid-configuration` ที่ระบุ `authorization_endpoint`, `token_endpoint` และ
  `userinfo_endpoint`
- รองรับ authorization code พร้อม PKCE (`S256`) ถ้ามี client secret Queen จะส่งใน body ของคำขอ (`client_secret_post`)
- ลงทะเบียน redirect URI เป็น `https://<ที่อยู่ของ Queen>/connectors/oauth/callback` (ผู้ดูแล Queen แจ้งค่าจริงให้)
- รองรับ scope `openid` และ `email` ซึ่ง Queen ขอเสมอ
- อีเมลจาก userinfo ต้องตรงกับอีเมลที่ผู้ใช้ใช้กับ Queen และ `email_verified` ต้องไม่เป็น `false`
- ควรออก refresh token ไม่อย่างนั้นผู้ใช้ต้องเชื่อมบัญชีใหม่เมื่อ access token หมดอายุ
- ทุกคนต้องเห็นรายการ tools เดียวกัน ให้ตรวจสิทธิ์ตอนเรียก tool
- **ตอบ 401 เฉพาะเมื่อ token ใช้ไม่ได้แล้ว** เพราะ Queen จะลบการเชื่อมบัญชีของคนนั้นทันที ถ้าผู้ใช้แค่ไม่มีสิทธิ์
  ให้ตอบผลลัพธ์ที่มี `isError: true`

## 6. ความปลอดภัย

- **เปิดเท่าที่จำเป็น** เริ่มจาก tool สำหรับอ่าน แล้วค่อยเพิ่ม tool ที่แก้ไขข้อมูล
- **แยก server สำหรับอ่านกับแก้ไข** ถ้าต้องให้สิทธิ์ต่างกัน Queen ให้สิทธิ์ทั้ง server ไม่ใช่ราย tool ใครที่ใช้ server
  ของคุณได้อยู่แล้วจะใช้ tool ใหม่ที่คุณเพิ่มได้ทันที
- **ตรวจ arguments ทุกครั้ง** ค่ามาจากโมเดล ให้ถือว่าเป็น input จากภายนอก และอย่านำไปต่อเป็น SQL หรือคำสั่ง shell
- **ให้ tool ที่แก้ไขข้อมูลเรียกซ้ำได้อย่างปลอดภัย** agent อาจเรียกใหม่หลังหมดเวลา ทั้งที่ครั้งแรกสำเร็จแล้ว
  ให้รับเลขอ้างอิงเพื่อกันการทำซ้ำ
- **ใช้ token เฉพาะสำหรับ Queen** มีสิทธิ์เท่าที่ tools ต้องใช้ และเพิกถอนได้โดยไม่กระทบระบบอื่น
- **ระวังข้อความที่บุคคลภายนอกเขียน** เช่น ความเห็นลูกค้า ในผลลัพธ์ อาจมีข้อความที่พยายามสั่ง agent
  ให้คืนเป็นฟิลด์ข้อมูลที่ระบุที่มาชัดเจน หรือไม่คืนถ้าไม่จำเป็น
- **จำกัดอัตราและบันทึกการเรียกฝั่งคุณด้วย** ขีดจำกัดของ Queen คิดแยกตามผู้เรียก ไม่ใช่ยอดรวมต่อ server ของคุณ

Queen บันทึกว่าใครเรียก tool ใด เมื่อใด และผลเป็นอย่างไร ส่วน arguments และผลลัพธ์จะถูกเก็บก็ต่อเมื่อผู้ดูแล Queen
เปิดการเก็บไว้ ถ้าข้อมูลของคุณอ่อนไหว ให้ตกลงเรื่องนี้กับผู้ดูแลก่อน

## 7. ข้อมูลที่ต้องส่งให้ผู้ดูแล Queen

```
ชื่อระบบ (อังกฤษ สั้น ๆ เช่น shop):
MCP server URL:
วิธียืนยันตัวตน: token ร่วม / บัญชีรายคน
ชื่อ header (เฉพาะ token ร่วมที่ไม่ใช้ Authorization: Bearer):
OAuth issuer, client ID, scopes (เฉพาะบัญชีรายคน):
รายการ tools และระบุว่าแต่ละตัวอ่านหรือแก้ไขข้อมูล:
ใครควรใช้ได้:
ข้อมูลอ่อนไหวที่อาจอยู่ในผลลัพธ์:
อัตราเรียกสูงสุดที่ระบบรับได้:
ผู้ติดต่อเมื่อระบบขัดข้อง:
```

ส่ง **token หรือ client secret แยกต่างหาก** ผ่านช่องทางที่ปลอดภัยซึ่งตกลงกันไว้ อย่าใส่ในอีเมลหรือแชตเดียวกับข้อมูลข้างต้น

ถ้า firewall ของคุณอนุญาตเฉพาะบาง IP ให้ขอ IP ขาออกของ Queen จากผู้ดูแล

## 8. แก้ปัญหา

| อาการ | สาเหตุที่พบบ่อย |
|---|---|
| ไม่เห็น tools เลย | Queen เข้าไม่ถึง URL, token ผิด, ใบรับรอง TLS ไม่ผ่าน หรือผู้ใช้ยังไม่ได้รับสิทธิ์ |
| ไม่เห็น tool ที่เพิ่งเพิ่ม | รอประมาณ 1 นาที แล้วให้ agent โหลดรายการ tools ใหม่ |
| HTTP 307 หรือ 308 ตอนทดสอบ | URL มี `/` ท้ายไม่ตรงกับที่ server ใช้ หรือ proxy redirect จาก http ไป https |
| HTTP 421 (ตัวอย่าง Python) | `MCP_PUBLIC_HOST` ไม่ตรงกับ header `Host` ที่ proxy ส่งมา |
| HTTP 406 | Client หรือ proxy ไม่ได้ส่ง `Accept: application/json, text/event-stream` |
| "did not answer. Try again later." | หมดเวลา, HTTP 4xx/5xx หรือคำตอบใหญ่เกิน ดู log ฝั่งคุณในเวลาเดียวกัน |
| ผู้ใช้ต้องเชื่อมบัญชีซ้ำบ่อย | Server ตอบ 401 ทั้งที่ token ยังใช้ได้ หรือ provider ไม่ออก refresh token |

ถ้ายังแก้ไม่ได้ ให้ส่งเวลาที่เกิดปัญหา (พร้อมเขตเวลา) ชื่อ tool และข้อความใน log ฝั่งคุณให้ผู้ดูแล Queen โดยตัด token ออกก่อน
