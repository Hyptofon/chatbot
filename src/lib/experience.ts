import { setupBlueprint } from "./blueprints";
// Each wave is sampled as a stack of curves. Bright points follow the same
// surface, so they stay attached when a pointer disturbs it.
const hero = document.querySelector<HTMLElement>(".hero")!;
const art = hero.querySelector<HTMLElement>(".hero-art")!;
const reduced = matchMedia("(prefers-reduced-motion: reduce)");
const pause = hero.querySelector<HTMLButtonElement>(".stop-motion")!;
const light = hero.querySelector<HTMLButtonElement>(".sky-change")!;
const progress = document.querySelector<HTMLElement>(".reading-progress")!;
const about = document.querySelector<HTMLElement>(".about-section")!;
const ribbon = document.querySelector<HTMLElement>(".ribbon")!;
const clamp = (x: number) => Math.max(0, Math.min(1, x));
let paused = false;
let dawn = false;
let scrollAmount = 0;
let scheduled = false;
function scrollScene() {
  scheduled = false;
  const height = innerHeight;
  progress.style.setProperty(
    "--progress",
    String(
      clamp(
        scrollY / Math.max(1, document.documentElement.scrollHeight - height),
      ),
    ),
  );
  if (paused || reduced.matches) return;
  const bounds = hero.getBoundingClientRect();
  scrollAmount = clamp(-bounds.top / bounds.height);
  art.style.setProperty("--depth", String(scrollAmount));
  const book = about.getBoundingClientRect();
  about.style.setProperty(
    "--open",
    String(clamp((height - book.top) / (height * 0.6 + book.height * 0.24))),
  );
  ribbon.style.setProperty(
    "--shift",
    clamp((height - book.bottom) / (height + ribbon.offsetHeight)) * -38 + "vw",
  );
}
function scheduleScroll() {
  if (!scheduled) {
    scheduled = true;
    requestAnimationFrame(scrollScene);
  }
}
window.addEventListener("scroll", scheduleScroll, { passive: true });
window.addEventListener("resize", scheduleScroll);
document.fonts.ready.then(scheduleScroll);
scrollScene();

function makeSurface(canvas: HTMLCanvasElement) {
  const ctx = canvas.getContext("2d", { alpha: true });
  if (!ctx) return;
  const isHero = hero.contains(canvas);
  const target = isHero ? hero : canvas.parentElement!;
  let w = 0,
    h = 0,
    visible = false,
    frame = 0,
    last = 0,
    time = 0;
  let x = 0.72,
    y = 0.5,
    tx = x,
    ty = y,
    force = 0,
    focus = 0;
  const maxSamples = 245;
  const py = new Float32Array(maxSamples + 1);
  const stars = Array.from({ length: isHero ? 260 : 70 }, () => [
    Math.random(),
    Math.random(),
    Math.random(),
  ]);
  function draw() {
    if (!ctx || !w || !h) return;
    const mobile = w < 761;
    const lines = mobile ? 30 : 48;
    const n = Math.min(maxSamples, Math.ceil(w / 6));
    const base = isHero ? (mobile ? 0.77 : 0.62) : 0.6;
    const amplitude =
      mobile && isHero ? w * 0.53 : Math.min(h * 0.52, w * 0.29);
    const t = time * 0.32;
    ctx.clearRect(0, 0, w, h);
    ctx.fillStyle = "#b7eaff";
    for (const [sx, sy, size] of stars) {
      const a = sy * h + 14 * Math.sin(t + sx * 20) - scrollAmount * size * 48;
      const b = sx * w + force * (x - 0.5) * size * 25;
      const r = size * 1.8 + 0.3;
      ctx.globalAlpha = (0.42 + 0.3 * Math.sin(sx * 830 + t * 4)) * size;
      ctx.fillRect(b, a, r, r);
      if (size > 0.95) {
        ctx.fillRect(b - 3, a + 0.7, 8, 0.6);
        ctx.fillRect(b + 0.7, a - 3, 0.6, 8);
      }
    }
    const warm = dawn && isHero;
    const shades = warm
      ? ["#ff9964", "#ffc08d", "#ffe8c8"]
      : ["#366dff", "#53baff", "#a2f6ff"];
    // A twisted sheet with two differently paced tides.

    for (let j = 0; j < lines; j++) {
      const z = j / (lines - 1) - 0.5;
      const band = Math.abs(z);
      const color = shades[j % 12 === 0 ? 2 : band < 0.23 ? 1 : 0];
      ctx.beginPath();
      for (let i = 0; i <= n; i++) {
        const u = i / n;
        const phase = u * 6.4 + t * 0.75;
        const swell =
          0.44 * Math.sin(phase + z * 2.4) +
          0.26 * Math.sin(phase * 1.63 - t * 1.7 - z * 3.5);
        const distance = ((u - x) * w) / amplitude;
        const offset = ((base - y) * h) / amplitude + swell;
        const bend =
          force *
          0.19 *
          Math.exp(-distance * distance * 4 - offset * offset * 2);

        py[i] =
          h * base +
          amplitude *
            (swell + z * 0.76 + 0.1 * Math.cos(12 * u + t * 2 + z * 6) - bend);
        ctx.lineTo(u * w, py[i]);
      }
      ctx.strokeStyle = color;
      ctx.lineWidth = j % 12 === 0 ? 1 : 0.65;
      ctx.globalAlpha = (j % 12 === 0 ? 0.53 : 0.32) * (1 - band * 1.45);
      ctx.stroke();
      ctx.fillStyle = color;
      ctx.globalAlpha = 0.78 - band * 0.59;
      const stride = 3 + (j % 5);
      for (let k = 0; k < n; k += stride) {
        const i = (k + ((time * (3 + (j % 7)) + j * 11) % stride)) % n;
        const a = Math.floor(i);
        const r = (k + j) % 11 === 0 ? 2 : 1.1;
        ctx.fillRect((w * i) / n, py[a] + (py[a + 1] - py[a]) * (i - a), r, r);
      }
    }
  }
  function tick(now: number) {
    frame = requestAnimationFrame(tick);
    if (now - last < (w < 760 ? 40 : 30)) return;
    time += Math.min(0.06, (now - last) / 1000);
    last = now;
    force += (focus - force) * 0.09;
    x += (tx - x) * 0.14;
    y += (ty - y) * 0.14;
    draw();
  }
  function sync() {
    cancelAnimationFrame(frame);
    const moving =
      !paused &&
      !reduced.matches &&
      visible &&
      !document.hidden &&
      !document.querySelector(".chat-dialog[open]");
    target.classList.toggle("scene-idle", !moving);
    if (moving) frame = requestAnimationFrame(tick);
    else if (visible) draw();
  }
  new ResizeObserver(() => {
    w = canvas.clientWidth;
    h = canvas.clientHeight;
    const scale = Math.min(devicePixelRatio, 1.6, 2400 / Math.max(1, w));
    canvas.width = Math.round(w * scale);
    canvas.height = Math.round(h * scale);
    ctx.setTransform(scale, 0, 0, scale, 0, 0);
    draw();
  }).observe(canvas);
  new IntersectionObserver(([entry]) => {
    visible = entry.isIntersecting;
    sync();
  }).observe(canvas);
  target.addEventListener("pointermove", (event) => {
    if (paused || reduced.matches || event.pointerType === "touch") return;
    const box = canvas.getBoundingClientRect();
    tx = (event.clientX - box.left) / w;
    ty = (event.clientY - box.top) / h;
    focus = 1;
    if (isHero) {
      art.style.setProperty("--rotate-y", (tx - 0.65) * 16 + "deg");
      art.style.setProperty("--rotate-x", (0.5 - ty) * 14 + "deg");
    }
  });
  target.addEventListener("pointerleave", () => {
    focus = 0;
    if (isHero) {
      art.style.removeProperty("--rotate-x");
      art.style.removeProperty("--rotate-y");
    }
  });
  document.addEventListener("visibilitychange", sync);
  new MutationObserver(sync).observe(document.body, {
    attributes: true,
    attributeFilter: ["style"],
  });
  return sync;
}
const surfaces = Array.from(
  document.querySelectorAll<HTMLCanvasElement>(".current"),
  makeSurface,
);
const blueprints = Array.from(
  document.querySelectorAll<HTMLElement>(".topic-card"),
  (card) => setupBlueprint(card, () => !paused && !reduced.matches),
);
function update() {
  blueprints.forEach((end) => end?.());
  document.body.classList.toggle("still", paused || reduced.matches);
  if (paused || reduced.matches) {
    art.style.removeProperty("--rotate-x");
    art.style.removeProperty("--rotate-y");
    art.style.removeProperty("--depth");
    about.style.removeProperty("--open");
    ribbon.style.removeProperty("--shift");
  }
  pause.setAttribute("aria-pressed", String(paused));
  pause.setAttribute(
    "aria-label",
    paused ? "Відновити анімації" : "Призупинити анімації",
  );
  surfaces.forEach((sync) => sync?.());
  scheduleScroll();
}
pause.addEventListener("click", () => {
  paused = !paused;
  update();
});
reduced.addEventListener("change", update);
light.addEventListener("click", () => {
  dawn = !dawn;
  hero.classList.toggle("dawn", dawn);
  light.setAttribute("aria-pressed", String(dawn));
  light.querySelector("span")!.textContent = dawn ? "Ніч" : "Світанок";
  surfaces.forEach((sync) => sync?.());
});
for (const card of document.querySelectorAll<HTMLElement>(
  ".topic-card,.round-cta,.button-blue,.nav-chat",
)) {
  card.addEventListener("pointermove", (e) => {
    if (paused || reduced.matches || e.pointerType === "touch") return;
    const b = card.getBoundingClientRect();
    card.style.setProperty("--mx", e.clientX - b.left + "px");
    card.style.setProperty("--my", e.clientY - b.top + "px");
  });
}
update();
