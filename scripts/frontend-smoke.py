"""Browser acceptance checks with an explicit mock API, never a fake production answer.

Install: python -m pip install playwright && python -m playwright install chromium
Run with a local server: python scripts/frontend-smoke.py http://127.0.0.1:4321
Uses installed Chrome if available, otherwise Playwright Chromium.
"""
import re
import json
import sys
from pathlib import Path
from playwright.sync_api import sync_playwright, expect

BASE = sys.argv[1] if len(sys.argv) > 1 else 'http://127.0.0.1:4321'
ARTIFACTS = Path('artifacts')
ARTIFACTS.mkdir(exist_ok=True)
ANSWER = 'Для вступу підготуйте документи. Уточніть обрану освітню програму.'
QUESTION = 'Які документи потрібні для вступу?'
SOURCE = 'internal-admission-file.pdf'

with sync_playwright() as p:
    try:
        browser = p.chromium.launch(channel='chrome', headless=True)
    except Exception:
        browser = p.chromium.launch(headless=True)
    context = browser.new_context(viewport={'width': 1440, 'height': 1000}, reduced_motion='reduce')
    page = context.new_page()
    page.set_default_timeout(15000)
    errors = []
    requests = []
    mode = {'value': 'ok'}
    page.on('pageerror', lambda error: errors.append(str(error)))

    def api(route):
        path = route.request.url.split('/api/v1/')[-1]
        if path.startswith('suggestions'):
            route.fulfill(json=[])
        elif path == 'feedback':
            requests.append(route.request.post_data_json)
            route.fulfill(json={'ok': True})
        elif path == 'chat/stream':
            requests.append(route.request.post_data_json)
            if mode['value'] == 'error':
                route.fulfill(status=500, body='Test service unavailable')
            elif mode['value'].startswith('html'):
                status = int(mode['value'][4:])
                route.fulfill(status=status, content_type='text/html', body='<!doctype html><html><style>SECRET_SERVER_TRACE{color:red}</style><body>PRIVATE_UPSTREAM_DETAILS</body></html>' * 100)
            elif mode['value'] == 'sse_error':
                route.fulfill(content_type='text/event-stream', body='event: error\ndata: {"error":"internal_error","message":"<html>PRIVATE_UPSTREAM_DETAILS</html>"}\n\n')
            elif mode['value'] == 'rate':
                route.fulfill(status=429, body='Rate limit')
            elif mode['value'] == 'truncated':
                route.fulfill(content_type='text/event-stream', body='data: Incomplete answer\n\n')
            elif mode['value'] == 'timeout':
                pass  # Hold the request until the client aborts it.
            else:
                stream = 'event: sources\ndata: ' + json.dumps([{'document_name': SOURCE, 'score': .9, 'page_number': 1}]) + '\n\n'
                stream += 'event: meta\ndata: {"query_hash":"test-query"}\n\n'
                stream += 'data: ' + ANSWER + '\n\ndata: [DONE]\n\n'
                route.fulfill(content_type='text/event-stream', body=stream)
        else:
            route.fulfill(json=[])

    context.route('**/api/v1/**', api)
    page.goto(BASE, wait_until='networkidle')
    expect(page.locator('.floating-chat')).to_be_hidden()
    expect(page.locator('.stop-motion')).to_be_hidden()
    expect(page.locator('.hero')).to_have_class(re.compile(r'.*scene-idle.*'))
    page.emulate_media(reduced_motion="no-preference")
    page.locator('.sky-change').click()
    expect(page.locator('.sky-change')).to_have_attribute('aria-pressed', 'true')
    page.locator('.sky-change').click()
    page.locator('.stop-motion').click()
    expect(page.locator('.hero')).to_have_class(re.compile(r'.*scene-idle.*'))
    page.locator('.stop-motion').click()
    page.locator('.topic-card').first.hover()
    expect(page.locator('.projecting canvas')).to_be_visible()
    page.mouse.move(0,0)
    page.emulate_media(reduced_motion="reduce")
    page.evaluate("window.scrollTo({top:0,behavior:'instant'})")
    expect(page).to_have_title('Kafedra.AI — знання починаються із запитання')
    assert page.evaluate('document.documentElement.scrollWidth <= innerWidth'), 'Desktop overflow'
    # Reduced motion also makes below-the-fold content visible for a full-page review.
    page.screenshot(path=str(ARTIFACTS / 'landing-desktop.png'), full_page=True)
    standalone = context.new_page()
    for width, height in [(1366,768), (1440,844), (390,844), (320,740)]:
        standalone.set_viewport_size({'width':width, 'height':height})
        standalone.goto(BASE + '/chat', wait_until='networkidle')
        expect(standalone.locator('.cb-suggestion-chip').last).to_be_in_viewport(ratio=1)
        assert standalone.locator('.cb-welcome h1').bounding_box()['x'] + standalone.locator('.cb-welcome h1').bounding_box()['width'] <= standalone.locator('.arch-scene').bounding_box()['x']
    standalone.evaluate("""sessionStorage.setItem('cb_messages', JSON.stringify(
        Array.from({length:20}, (_,i)=>({id:String(i),role:i%2?'assistant':'user',
          content:'Перевірка прокручування',timestamp:Date.now()}))))""")
    standalone.reload(wait_until='networkidle')
    expect(standalone.locator('.cb-sky')).to_have_count(0)
    standalone.locator('.cb-main').evaluate('el=>el.scrollTop=0')
    expect(standalone.locator('.cb-jump')).to_be_in_viewport()
    standalone.locator('.cb-jump').click()
    assert standalone.locator('.cb-main').evaluate('el=>el.scrollHeight-el.scrollTop-el.clientHeight<2')
    standalone.close()
    hero_trigger = page.locator('.hero-actions [data-open-chat]')
    hero_trigger.click()
    expect(page.locator('.cb-input')).to_be_visible()
    expect(page.locator('.cb-brand__title')).to_have_text('Kafedra.AI')
    expect(page.locator('.chat-panel-top')).to_have_count(0)
    expect(page.locator('.cb-sky')).to_be_visible()
    expect(page.locator('.cb-expand')).to_have_attribute('href', '/chat')
    page.get_by_role('button', name='Змінити тему').click()
    expect(page.locator('.cb-app')).to_have_attribute('data-theme', 'light')
    page.get_by_role('button', name='Змінити тему').click()
    expect(page.locator('.cb-app')).to_have_attribute('data-theme', 'dark')
    page.screenshot(path=str(ARTIFACTS / 'chat-desktop.png'))
    page.keyboard.press('Escape')
    expect(page.locator('dialog')).not_to_be_visible()
    expect(hero_trigger).to_be_focused()
    assert page.evaluate('document.body.style.overflow') == ''
    preview = page.locator('.preview-input input')
    preview.fill("Моє запитання")
    preview.press("Enter")
    expect(page.locator('.cb-input')).to_have_value("Моє запитання")
    page.keyboard.press("Escape")
    expect(preview).to_be_focused()
    expect(page.locator('.floating-chat')).to_be_visible()
    page.locator('.topic-card').first.click()
    expect(page.locator('.cb-input')).to_have_value(QUESTION)
    page.locator('.cb-send-btn').click()
    expect(page.locator('.cb-message--assistant').last).to_contain_text(ANSWER)
    expect(page.locator('.cb-stop-btn')).to_have_count(0)
    assert requests[-1]['message'] == QUESTION
    assert requests[-1]['language'] == 'uk'
    assert SOURCE not in page.locator('body').inner_text()
    assert 'sources' not in page.evaluate('sessionStorage.getItem("cb_messages")')
    expect(page.locator('.cb-sources')).to_have_count(0)
    page.get_by_role('button', name='Позначити відповідь як корисну').last.click()
    expect(page.locator('.cb-feedback__btn.is-rated')).to_have_count(1)
    assert requests[-1] == {'query_hash': 'test-query', 'feedback': 1}
    page.get_by_role('button', name='EN', exact=True).click()
    expect(page.locator('.cb-input')).to_have_attribute('placeholder', 'What would you like to know?')
    page.get_by_role('button', name='UA', exact=True).click()
    mode['value'] = 'error'
    page.locator('.cb-input').fill('Тест помилки')
    page.locator('.cb-send-btn').click()
    expect(page.locator('.cb-error-banner')).to_be_visible()
    mode['value'] = 'ok'
    page.get_by_role('button', name='Повторити', exact=True).click()
    expect(page.locator('.cb-error-banner')).to_have_count(0)
    expect(page.locator('.cb-message--assistant').last).to_contain_text(ANSWER)
    for failure in ['html404', 'html502', 'html200', 'sse_error']:
        mode['value'] = failure
        page.locator('.cb-input').fill('Test upstream error')
        page.locator('.cb-send-btn').click()
        notice = page.locator('.cb-error-banner')
        expect(notice).to_be_visible()
        assert 'PRIVATE_UPSTREAM_DETAILS' not in page.locator('body').inner_text()
        assert 'SECRET_SERVER_TRACE' not in page.locator('body').inner_text()
        assert len(notice.inner_text()) < 350
        assert notice.bounding_box()['height'] < 260
    page.screenshot(path=str(ARTIFACTS / 'chat-error-desktop.png'))
    mode['value'] = 'rate'
    page.locator('.cb-input').fill('Тест ліміту')
    page.locator('.cb-send-btn').click()
    expect(page.locator('.cb-rate-limit-banner')).to_be_visible()
    mode['value'] = 'ok'
    page.get_by_role('button', name='Новий чат', exact=False).click()
    expect(page.locator('.cb-rate-limit-banner')).to_have_count(0)
    mode['value'] = 'truncated'
    page.locator('.cb-input').fill('Тест обриву потоку')
    page.locator('.cb-send-btn').click()
    expect(page.locator('.cb-error-banner')).to_be_visible()
    expect(page.locator('.cb-stop-btn')).to_have_count(0)
    page.clock.install()
    mode['value'] = 'timeout'
    page.locator('.cb-input').fill('Тест таймауту')
    page.locator('.cb-send-btn').click()
    page.wait_for_function('document.querySelector(".cb-stop-btn") !== null')
    page.clock.fast_forward(46000)
    expect(page.locator('.cb-error-banner')).to_be_visible()
    expect(page.locator('.cb-stop-btn')).to_have_count(0)
    page.locator('.cb-input').fill('Test cancellation')
    page.locator('.cb-send-btn').click()
    expect(page.locator('.cb-stop-btn')).to_be_visible()
    page.locator('.cb-input').fill('My next question')
    page.locator('.cb-stop-btn').click()
    expect(page.locator('.cb-stop-btn')).to_have_count(0)
    expect(page.locator('.cb-input')).to_have_value('My next question')
    mode['value'] = 'ok'
    page.keyboard.press('Escape')
    page.goto(BASE + '/chat', wait_until='networkidle')
    expect(page.locator('.cb-input')).to_be_visible()
    expect(page.locator('.cb-input')).to_have_value('My next question')
    expect(page.locator('.cb-app--workspace')).to_have_count(1)
    expect(page.locator('.cb-workspace-rail')).to_have_count(0)
    expect(page.locator('.cb-back-to-site')).to_have_attribute('href', '/')
    expect(page.get_by_role('link', name='Повернутися на сайт')).to_be_visible()
    page.locator('.cb-input').fill(QUESTION)
    page.keyboard.press('Enter')
    expect(page.locator('.cb-message--assistant').last).to_contain_text(ANSWER)
    page.reload(wait_until='networkidle')
    expect(page.locator('.cb-message--assistant').last).to_contain_text(ANSWER)
    expect(page.locator('.cb-sources')).to_have_count(0)
    page.screenshot(path=str(ARTIFACTS / 'chat-full.png'))
    page.goto(BASE, wait_until='networkidle')
    for width in [320, 390, 768, 1024]:
        page.set_viewport_size({'width': width, 'height': 844})
        assert page.evaluate('document.documentElement.scrollWidth <= innerWidth'), f'Overflow at {width}'
    page.set_viewport_size({'width': 390, 'height': 844})
    page.screenshot(path=str(ARTIFACTS / 'landing-mobile.png'), full_page=True)
    page.locator('.menu-toggle').click()
    expect(page.locator('#mobile-nav')).to_be_visible()
    page.locator('#mobile-nav a[href="#questions"]').click()
    expect(page.locator('#mobile-nav')).not_to_be_visible()
    page.locator('.faq-list summary').first.click()
    expect(page.locator('.faq-list details').first).to_have_attribute('open', '')
    page.locator('.floating-chat').click()
    expect(page.locator('.cb-input')).to_be_visible()
    panel = page.locator('.chat-panel').bounding_box()
    assert panel and panel['x'] == 0 and panel['width'] == 390
    page.screenshot(path=str(ARTIFACTS / 'chat-mobile.png'))
    page.get_by_role('button', name='Новий чат', exact=True).click()
    expect(page.locator('.cb-welcome')).to_be_visible()
    page.screenshot(path=str(ARTIFACTS / 'chat-mobile-empty.png'))
    mode['value'] = 'html404'
    page.locator('.cb-input').fill('Test unavailable service')
    page.locator('.cb-send-btn').click()
    expect(page.locator('.cb-error-banner')).to_be_visible()
    page.screenshot(path=str(ARTIFACTS / 'chat-error-mobile.png'))
    for width in [320, 390, 768, 1024]:
        page.set_viewport_size({'width': width, 'height': 844})
        assert page.locator('.cb-app').evaluate('(el) => el.scrollWidth <= el.clientWidth'), f'Chat overflow at {width}'
    page.get_by_role('button', name='Закрити чат').click()
    expect(page.locator('dialog')).not_to_be_visible()
    assert not errors, errors
    print('PASS: sky switch, pause, particle hover, landing and chat at 4 widths, drawer, focus, Escape, prompt, SSE, hidden sources, feedback, languages, retry, rate limit, reset, truncated stream, timeout, HTML 404/502/200 and SSE error sanitization, /chat, session restore, mobile menu, FAQ, reduced motion.')
    browser.close()
