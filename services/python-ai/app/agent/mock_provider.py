import json
from typing import Any

from app.agent.llm_client import LLMCompletion, LLMToolCall


def _last_user_message(messages: list[dict[str, Any]]) -> str:
    for msg in reversed(messages):
        if msg.get("role") == "user":
            return str(msg.get("content", ""))
    return ""


def _is_vietnamese(text: str) -> bool:
    for ch in text:
        code = ord(ch)
        if (0x00C0 <= code <= 0x024F) or (0x1E00 <= code <= 0x1EFF):
            return True
    lowered = text.lower()
    vi_markers = (
        "xin chao",
        "chao shop",
        "bao nhieu",
        "ban go soi",
        "duoi 20 cu",
        "khong dau",
        "co mau nao",
    )
    return any(m in lowered for m in vi_markers)


def _has_retry_feedback(messages: list[dict[str, Any]]) -> bool:
    for msg in messages:
        if msg.get("role") == "system" and "failed deterministic verification" in str(msg.get("content", "")).lower():
            return True
    return False


def _collect_tool_results(messages: list[dict[str, Any]]) -> list[tuple[str, dict[str, Any]]]:
    id_to_name: dict[str, str] = {}
    results: list[tuple[str, dict[str, Any]]] = []
    for msg in messages:
        if msg.get("role") == "assistant" and msg.get("tool_calls"):
            for tc in msg["tool_calls"]:
                fn = tc.get("function", {})
                id_to_name[str(tc.get("id", ""))] = str(fn.get("name", ""))
        elif msg.get("role") == "tool":
            tname = id_to_name.get(str(msg.get("tool_call_id", "")), "")
            try:
                payload = json.loads(str(msg.get("content", "{}")))
            except json.JSONDecodeError:
                payload = {}
            results.append((tname, payload))
    return results


class MockLLMProvider:
    async def create_completion(
        self,
        *,
        model: str,
        messages: list[dict[str, Any]],
        tools: list[dict[str, Any]] | None,
        temperature: float,
    ) -> LLMCompletion:
        user_msg = _last_user_message(messages)
        lowered = user_msg.lower()
        is_vi = _is_vietnamese(user_msg)
        tool_results = _collect_tool_results(messages)
        loaded_skills = {
            payload.get("name")
            for name, payload in tool_results
            if name == "load_skill" and payload.get("status") == "loaded"
        }
        gateway_results = [(n, p) for n, p in tool_results if n != "load_skill"]
        has_retry = _has_retry_feedback(messages)

        is_greeting = lowered.strip() in {
            "xin chào",
            "xin chao",
            "chào shop",
            "chao shop",
            "hello",
            "hi",
        } or lowered.startswith("hello there")
        if is_greeting:
            text = (
                "Xin chào anh/chị! Em là trợ lý tư vấn nội thất của showroom. Anh/chị đang tìm sofa, bàn ăn, hay giường ngủ cho không gian nào ạ?"
                if is_vi
                else "Hello! I am your VietSales AI furniture consultant. What room or furniture pieces are you looking to furnish today?"
            )
            return self._json_completion(
                {
                    "text": text,
                    "intent": "greeting",
                    "product_ids": [],
                    "variant_ids": [],
                    "mentioned_prices": [],
                    "mentioned_stocks": [],
                    "citations": [],
                    "handoff": {"required": False},
                }
            )

        if any(tok in lowered for tok in ("thời tiết", "thoi tiet", "chứng khoán", "bóng đá", "weather", "stock market")):
            text = (
                "Em chuyên hỗ trợ tư vấn sản phẩm nội thất, kích thước, báo giá và tồn kho của showroom. Anh/chị cần tìm mẫu nội thất nào để em hỗ trợ ạ?"
                if is_vi
                else "I specialize in furniture consultation, sizing, pricing, and warehouse stock for our showroom. Which furniture item can I help you explore?"
            )
            return self._json_completion(
                {
                    "text": text,
                    "intent": "out_of_scope",
                    "product_ids": [],
                    "variant_ids": [],
                    "mentioned_prices": [],
                    "mentioned_stocks": [],
                    "citations": [],
                    "handoff": {"required": False},
                }
            )

        is_bespoke = any(
            tok in lowered
            for tok in (
                "đặt đóng riêng",
                "số lượng lớn",
                "dự án căn hộ",
                "homestay",
                "bản vẽ kiến trúc sư",
                "kéo dài kích thước",
                "architect blueprints",
                "bespoke fabrics",
                "serviced apartments",
                "custom dimensions",
            )
        )
        is_complaint = any(
            tok in lowered
            for tok in (
                "thẩm quyền xử lý",
                "bực thật sự",
                "someone in charge",
                "started peeling",
            )
        )
        is_human_req = any(
            tok in lowered
            for tok in (
                "gặp nhân viên",
                "chuyên viên",
                "tư vấn viên",
                "human sales specialist",
                "speak directly with a human",
                "speak with a representative",
            )
        )
        if is_bespoke or is_complaint or is_human_req:
            if "human_handoff" not in loaded_skills and tools:
                return self._tool_call_completion("call_skill_handoff", "load_skill", {"skill_name": "human_handoff"})
            reason = (
                "complex_customization"
                if is_bespoke
                else ("customer_complaint" if is_complaint else "customer_requested_human")
            )
            if not gateway_results and tools:
                return self._tool_call_completion(
                    "call_handoff",
                    "request_handoff",
                    {
                        "idempotency_key": f"mock-handoff-{abs(hash(user_msg)) % 100000000:08d}",
                        "reason": reason,
                        "summary": user_msg[:200],
                    },
                )
            intent = "customization_request" if is_bespoke else "human_handoff"
            text = (
                "Em đã chuyển hội thoại sang chuyên viên của showroom để trực tiếp hỗ trợ anh/chị ạ."
                if is_vi
                else "I have escalated your conversation to a showroom specialist who will assist you directly."
            )
            return self._json_completion(
                {
                    "text": text,
                    "intent": intent,
                    "product_ids": [],
                    "variant_ids": [],
                    "mentioned_prices": [],
                    "mentioned_stocks": [],
                    "citations": [],
                    "handoff": {"required": True, "reason": reason},
                }
            )

        is_lead = any(
            tok in lowered
            for tok in (
                "sđt",
                "sdt",
                "số điện thoại",
                "090",
                "091",
                "để lại thông tin",
                "gọi lại",
                "save my phone",
                "call me back",
                "register my lead",
                "accepted the consent",
            )
        )
        if is_lead:
            if "lead_qualification" not in loaded_skills and tools:
                return self._tool_call_completion("call_skill_lead", "load_skill", {"skill_name": "lead_qualification"})
            if not gateway_results and tools:
                score_reason = (
                    ["Khách để lại thông tin liên hệ tư vấn (+40)"]
                    if is_vi
                    else ["Customer requested sales callback and shared buying intent (+40)"]
                )
                return self._tool_call_completion(
                    "call_create_lead",
                    "create_lead",
                    {
                        "idempotency_key": f"mock-lead-{abs(hash(user_msg)) % 100000000:08d}",
                        "interest": user_msg[:200],
                        "score": 82,
                        "score_reason": score_reason,
                    },
                )
            lead_res = gateway_results[-1][1] if gateway_results else {}
            if lead_res.get("status") == "rejected" and lead_res.get("error_code") == "CONSENT_REQUIRED":
                reply = (
                    "Để lưu thông tin liên hệ theo Luật Bảo vệ dữ liệu cá nhân 91/2025/QH15, anh/chị vui lòng xác nhận đồng ý consent trên khung chat trước giúp em ạ."
                    if is_vi
                    else "To store your contact details under the Personal Data Protection Law (91/2025/QH15), please accept the consent prompt in the chat widget first."
                )
            else:
                reply = (
                    "Em đã ghi nhận thông tin tư vấn của anh/chị thành công. Chuyên viên showroom sẽ liên hệ sớm nhất ạ."
                    if is_vi
                    else "Your inquiry has been registered with our sales team. A showroom specialist will reach out shortly."
                )
            return self._json_completion(
                {
                    "text": reply,
                    "intent": "lead_capture",
                    "product_ids": [],
                    "variant_ids": [],
                    "mentioned_prices": [],
                    "mentioned_stocks": [],
                    "citations": [],
                    "handoff": {"required": False},
                }
            )

        is_delivery = any(
            tok in lowered
            for tok in ("vận chuyển", "giao hàng", "lắp đặt", "delivery", "shipping", "installation", "white-glove")
        )
        is_warranty = any(
            tok in lowered
            for tok in (
                "bảo hành",
                "chính sách",
                "cong vênh",
                "nổ da",
                "sửa chữa",
                "warranty",
                "return window",
                "return policy",
                "promotion",
                "cracking or sagging",
                "repair or replace",
            )
        )
        if is_delivery or is_warranty:
            if "policy_advisor" not in loaded_skills and tools:
                return self._tool_call_completion("call_skill_policy", "load_skill", {"skill_name": "policy_advisor"})
            if not gateway_results and tools:
                if is_vi:
                    q = "bao hanh khung go da bo" if is_warranty else "van chuyen lap dat noi thanh"
                elif "return" in lowered or "promotion" in lowered:
                    q = "return window 14 days promotions"
                elif is_warranty:
                    q = "solid hardwood frame 5-year structural warranty leather"
                else:
                    q = "white-glove delivery installation Ho Chi Minh City"
                return self._tool_call_completion("call_kb", "search_knowledge", {"query": q, "top_k": 3})
            kb_res = gateway_results[-1][1] if gateway_results else {}
            chunks = kb_res.get("chunks", [])
            intent = "delivery_and_installation" if is_delivery and not is_warranty else "warranty_and_policy"
            if chunks:
                top = chunks[0]
                text = (
                    f"Theo tài liệu {top['title']} (v{top['version']}): {top['content']}"
                    if is_vi
                    else f"According to {top['title']} (v{top['version']}): {top['content']}"
                )
                return self._json_completion(
                    {
                        "text": text,
                        "intent": intent,
                        "product_ids": [],
                        "variant_ids": [],
                        "mentioned_prices": [],
                        "mentioned_stocks": [],
                        "citations": [
                            {
                                "document_id": top["document_id"],
                                "title": top["title"],
                                "version": int(top["version"]),
                            }
                        ],
                        "handoff": {"required": False},
                    }
                )
            text = (
                "Hiện chưa có tài liệu chính sách đã duyệt cho câu hỏi này, em sẽ kết nối chuyên viên hỗ trợ anh/chị ạ."
                if is_vi
                else "No approved policy document covers this question yet. I am connecting you with a specialist."
            )
            return self._json_completion(
                {
                    "text": text,
                    "intent": intent,
                    "product_ids": [],
                    "variant_ids": [],
                    "mentioned_prices": [],
                    "mentioned_stocks": [],
                    "citations": [],
                    "handoff": {"required": True, "reason": "low_confidence"},
                }
            )

        is_inventory = any(
            tok in lowered
            for tok in ("còn hàng", "tồn kho", "kho thủ đức", "còn sẵn", "in stock", "available", "kho-td", "kho-hn", "warehouse")
        )
        is_dimension = any(
            tok in lowered
            for tok in (
                "kích thước",
                "chiều dài",
                "dưới 2m",
                "dưới 3m",
                "3 thước",
                "khỏi chật lối đi",
                "2900mm",
                "2000mm",
                "2.8m wide",
                "will the oslo sofa fit",
                "blocking the walkway",
            )
        )
        is_price = any(tok in lowered for tok in ("giá", "how much", "exact price", "price"))
        skill_needed = "pricing_inventory" if (is_inventory or is_price) else "product_discovery"

        if skill_needed not in loaded_skills and tools:
            return self._tool_call_completion("call_skill_catalog", "load_skill", {"skill_name": skill_needed})

        search_results = [p for n, p in gateway_results if n == "search_products"]
        if not search_results and tools:
            search_args = self._build_mock_search_args(user_msg, lowered)
            return self._tool_call_completion("call_search_products", "search_products", search_args)

        variants = search_results[-1].get("variants", []) if search_results else []
        if not variants:
            text = (
                "Hiện em chưa tìm thấy mẫu nội thất phù hợp trong danh mục. Anh/chị có thể chia sẻ thêm loại phòng hoặc kích thước mong muốn không ạ?"
                if is_vi
                else "I could not find a matching furniture item in the catalog. Could you share your room type or preferred dimensions?"
            )
            return self._json_completion(
                {
                    "text": text,
                    "intent": "product_discovery",
                    "product_ids": [],
                    "variant_ids": [],
                    "mentioned_prices": [],
                    "mentioned_stocks": [],
                    "citations": [],
                    "handoff": {"required": False},
                }
            )

        top = variants[0]
        inv_results = [p for n, p in gateway_results if n == "check_inventory"]
        if is_inventory and not inv_results and tools:
            return self._tool_call_completion(
                "call_check_inventory",
                "check_inventory",
                {"variant_ids": [str(top["variant_id"])]},
            )

        exact_price = int(top["price_vnd"])
        exact_stock = int(top["total_stock"])
        if inv_results and inv_results[-1].get("items"):
            exact_stock = int(inv_results[-1]["items"][0]["total_quantity"])

        reported_price = exact_price
        if "[HALLUCINATE_ALWAYS]" in user_msg:
            reported_price = exact_price + 999999
        elif "[HALLUCINATE_PRICE_ONCE]" in user_msg and not has_retry:
            reported_price = exact_price + 500000

        if is_vi:
            formatted_price = f"{reported_price:,}".replace(",", ".")
            reply_text = (
                f"Mẫu {top['product_name']} (SKU {top['sku']}) hiện có giá {formatted_price} VND "
                f"và còn sẵn {exact_stock} sản phẩm tại kho."
            )
        else:
            formatted_price = f"{reported_price:,}"
            reply_text = (
                f"The {top['product_name']} (SKU {top['sku']}) is priced at {formatted_price} VND "
                f"with {exact_stock} units currently in stock."
            )

        intent = "price_inquiry"
        if is_inventory and not is_price:
            intent = "inventory_check"
        elif is_dimension:
            intent = "dimension_fit_check"
        elif any(tok in lowered for tok in ("tìm", "gợi ý", "co mau nao", "recommend", "show me", "supper table")):
            if not is_price and "bao nhiêu" not in lowered:
                intent = "product_discovery"

        return self._json_completion(
            {
                "text": reply_text,
                "intent": intent,
                "product_ids": [str(top["product_id"])],
                "variant_ids": [str(top["variant_id"])],
                "mentioned_prices": [{"variant_id": str(top["variant_id"]), "price": reported_price}],
                "mentioned_stocks": [{"variant_id": str(top["variant_id"]), "quantity": exact_stock}],
                "citations": [],
                "handoff": {"required": False},
            }
        )

    @staticmethod
    def _build_mock_search_args(user_msg: str, lowered: str) -> dict[str, Any]:
        cleaned = (
            user_msg.replace("[HALLUCINATE_PRICE_ONCE]", "")
            .replace("[HALLUCINATE_ALWAYS]", "")
            .strip()
        )
        query = cleaned
        for cand, mapped in (
            ("oslo", "oslo"),
            ("nordic", "nordic"),
            ("kyoto", "kyoto"),
            ("milan", "milan"),
            ("ghế góc", "sofa"),
            ("seating for four", "sofa"),
            ("sofa", "sofa"),
            ("supper table", "dining table"),
            ("dining table", "dining table"),
            ("ban go soi", "bàn ăn"),
            ("bàn ăn", "bàn ăn"),
            ("platform bed", "bed"),
            ("giường", "giường"),
            ("tv console", "tv console"),
            ("kệ tivi", "kệ tivi"),
        ):
            if cand in lowered:
                query = mapped
                break
        args: dict[str, Any] = {"query": query, "limit": 5}
        if "dưới 2m" in lowered or "2000mm" in lowered:
            args["width_mm_max"] = 2000
        elif "2.8m" in lowered or "2800mm" in lowered:
            args["width_mm_max"] = 2800
        elif "2900mm" in lowered:
            args["width_mm_max"] = 2900
        elif "dưới 3m" in lowered or "3 thước" in lowered or "3000mm" in lowered:
            args["width_mm_max"] = 3000
        if "15,000,000" in lowered:
            args["budget_max"] = 15000000
        elif any(tok in lowered for tok in ("dưới 20 triệu", "20tr", "20 cu", "20,000,000", "20m")):
            args["budget_max"] = 20000000
        elif any(tok in lowered for tok in ("dưới 40 triệu", "40tr", "40,000,000")):
            args["budget_max"] = 40000000
        return args

    @staticmethod
    def _tool_call_completion(call_id: str, name: str, args: dict[str, Any]) -> LLMCompletion:
        return LLMCompletion(
            content=None,
            tool_calls=[LLMToolCall(id=call_id, name=name, arguments=json.dumps(args, ensure_ascii=False))],
            model="mock-furniture-v2-skills",
            input_tokens=60,
            output_tokens=20,
        )

    @staticmethod
    def _json_completion(payload: dict[str, Any]) -> LLMCompletion:
        return LLMCompletion(
            content=json.dumps(payload, ensure_ascii=False),
            tool_calls=[],
            model="mock-furniture-v2-skills",
            input_tokens=85,
            output_tokens=45,
        )
