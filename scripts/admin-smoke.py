"""Check the admin interface using Playwright responses, never a real account."""
import sys
from pathlib import Path
from playwright.sync_api import sync_playwright, expect

base = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:4322"
Path("artifacts").mkdir(exist_ok=True)
date = "2026-12-07T12:00:00Z"
question = "Які документи потрібні для вступу?"
model = dict(id="example/test", name="Тестова модель", context_length=32000,
             pricing={"prompt":0,"completion":0}, supports_text=True,
             availability_state="available", is_free=True, pricing_tier="FREE",
             supports_interactive_streaming=True, pricing_verified=True)
fixtures = {
    "analytics/summary": dict(total_queries=2034, avg_response_ms=1820),
    "analytics/daily": [dict(date=f"2026-11-{i:02}", total_queries=(i*23)%93+25) for i in range(1,31)],
    "analytics/top-queries": [dict(query_text=question,count=41)],
    "analytics/feedback": dict(total=100,positive=84,negative=16,ratio=.84),
    "audit": dict(entries=[dict(id=1,admin_email="admin@example.org",action="login",target="admin",created_at=date)],total=1),
    "queries": [dict(query_hash="abcd",query_text=question,response_ms=523,feedback=1,language="uk",sources_cnt=2,created_at=date)],
    "documents": [dict(id="1",filename="Правила вступу.pdf",doc_type="pdf",language="uk",chunk_count=13,uploaded_at=date)],
    "prompts": [dict(id=1,name="Вступ",language="uk",prompt_text="Тест",is_active=True,usage_count=12,avg_score=.9)],
    "models": dict(models=[model],selection_mode="auto_free",active_model=model,resolved_active_model_id=model["id"],source="api"),
    "auth/logout": {}
}
failure = False

def respond(route):
    path = route.request.url.split("/admin/")[-1].split("?")[0]
    if path == "auth/login":
        if route.request.post_data_json["password"] == "test":
            return route.fulfill(json={"token":"test"})
        return route.fulfill(status=502,content_type="text/html",body="<html>PRIVATE_TRACE</html>")
    if path == "auth/refresh":
        return route.fulfill(status=401,json={})
    if failure:
        return route.fulfill(status=503,json={})
    return route.fulfill(json=fixtures[path])

with sync_playwright() as pw:
    try:
        browser=pw.chromium.launch(channel="chrome")
    except Exception:
        browser=pw.chromium.launch()
    page=browser.new_page(device_scale_factor=.75, reduced_motion="reduce")
    page.set_default_timeout(6000)
    errors=[]
    page.on("pageerror",lambda e: errors.append(str(e)))
    page.route("**/admin/**", respond)
    for width in [1440,320,768,390]:
        page.set_viewport_size(dict(width=width,height=910))
        def check(name):
            page.wait_for_timeout(480)
            page.screenshot(path=f"artifacts/admin-{name}-{width}.png",full_page=True)
            assert page.evaluate("document.body.scrollWidth<=innerWidth"), (name,width)
            assert not errors,errors
        assert page.goto(base+"/missing-test").status==404
        check("404")
        page.goto(base+"/admin")
        password=page.locator("#admin-password")
        expect(password).to_be_visible()
        check("login")
        password.fill("invalid")
        password.press("Enter")
        expect(page.locator("#login-error")).to_be_visible()
        assert "PRIVATE_TRACE" not in page.locator("body").inner_text()
        password.fill("test")
        password.press("Enter")
        expect(page.locator(".admin-chart")).to_be_visible()
        page.locator(".admin-chart button").first.click()
        expect(page.locator("output")).to_contain_text("2026-11-01")
        check("overview")
        if width==1440:
            page.get_by_title("Світла",exact=True).click()
            check("light")
            page.get_by_title("Темна",exact=True).click()
            failure=True
            page.get_by_title("Оновити",exact=True).click()
            expect(page.locator(".admin-failure button")).to_be_visible()
            failure=False
            page.locator(".admin-failure button").click()
            expect(page.locator(".admin-chart")).to_be_visible()
        for i in range(1,6):
            if width<=950:
                page.locator(".admin-menu").click()
            page.locator("#admin-nav nav button").nth(i).click()
            page.wait_for_timeout(360)
            expect(page.locator("main h2")).to_be_visible()
            check(i)
            if width<=850:
                assert page.locator("table").first.evaluate("el=>el.parentElement.scrollWidth<=el.parentElement.clientWidth+1"), (i,width)
            if i == 2:
                page.get_by_label("Дії з документом").click()
                expect(page.get_by_role("menu")).to_be_visible()
                page.keyboard.press("Escape")
            if i==4 and width==390:
                page.get_by_text("Створити",exact=True).first.click()
                expect(page.get_by_role("dialog")).to_be_visible()
                check("dialog")
                page.keyboard.press("Escape")
        if width<=950:
            page.locator(".admin-menu").click()
        page.get_by_text("Вийти",exact=True).click()
        expect(password).to_be_visible()
        print("PASS", width)
    browser.close()

# This local review contains screenshots of fixtures only, never authenticated data.
screens = [("login","Вхід"),("overview","Аналітика"),("1","Запити"),("2","База знань"),
           ("3","Моделі"),("4","Промпти"),("5","Журнал дій"),("404","Помилка 404")]
links = "".join(f'<a href="#s{key}">{label}</a>' for key,label in screens)
sections = "".join(f'<section id="s{key}"><h2>{label}</h2><div><img alt="{label} на комп’ютері" src="admin-{key}-1440.png"><img alt="{label} на телефоні" src="admin-{key}-390.png"></div></section>' for key,label in screens)
Path("artifacts/admin-review.html").write_text(f"""<!doctype html>
<html lang="uk"><meta charset="UTF-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Kafedra.AI — огляд панелі керування</title>
<style>
body{{background:#0b1020;color:#f4f7fb;font:16px system-ui;margin:4vw}}
nav{{display:flex;gap:18px;flex-wrap:wrap}}a{{color:#7be7ff}}p{{color:#aeb9cc}}
section{{margin-block:60px}}div{{display:grid;grid-template-columns:3.7fr 1fr;gap:1.5vw}}
img{{width:100%;border:1px solid #293754}}
@media(max-width:680px){{div{{grid-template-columns:1fr}}}}
</style><h1>Kafedra.AI · Панель керування</h1>
<p>Знімки з тестовими даними для комп’ютера й телефона</p><nav>{links}</nav>{sections}
<h2>Світла тема</h2><img alt="Світла тема аналітики" src="admin-light-1440.png"></html>""",encoding="utf8")
