// Extrude the same SVG outlines that are shown when idle. Nothing runs until
// a visitor focuses a topic, so the links work independently of the canvas.
export function setupBlueprint(card: HTMLElement, canMove: () => boolean) {
  const holder = card.querySelector<HTMLElement>(".topic-illustration")!;
  const outline = holder.querySelector<SVGPathElement>(".plate path")!;
  const canvas = document.createElement("canvas");
  const ctx = canvas.getContext("2d");
  if (!ctx) return;
  canvas.width = 600;
  canvas.height = 400;
  ctx.scale(2, 2);
  const points: DOMPoint[] = [];
  let frame = 0,
    angle = 0,
    tilt = 0,
    targetX = 0,
    targetY = 0,
    started = 0;
  function paint(now: number) {
    if (!ctx || !canMove() || !card.matches(":hover,:focus-visible")) {
      holder.classList.remove("projecting");
      frame = 0;
      return;
    }
    const p = Math.min(1, (now - started) / 800);
    angle += (targetX - angle) * 0.1;
    tilt += (targetY - tilt) * 0.1;
    const yaw = angle + 0.24 * Math.sin(p * Math.PI);
    const c = Math.cos(yaw),
      s = Math.sin(yaw),
      u = Math.cos(tilt),
      v = Math.sin(tilt);
    ctx.clearRect(0, 0, 300, 200);
    for (let layer = -6; layer <= 6; layer++) {
      ctx.fillStyle =
        layer === 6 ? "#c2ffff" : layer > 0 ? "#76ddff" : "#458cff";
      ctx.globalAlpha = Math.abs(layer) === 6 ? 1 : 0.52;
      const z = layer * (2 + 4 * p);
      const radius = layer === 6 ? 1.85 : 1.15;
      for (const point of points) {
        const x = point.x - 110,
          y = point.y - 80;
        const depth = z * c - x * s;
        const scale = 470 / (470 - depth * u - y * v);
        ctx.fillRect(
          150 + (x * c + z * s) * scale,
          100 + (y * u - depth * v) * scale,
          radius,
          radius,
        );
      }
    }
    frame =
      p < 1 || Math.abs(angle - targetX) + Math.abs(tilt - targetY) > 0.002
        ? requestAnimationFrame(paint)
        : 0;
  }
  function start(x: number, y: number) {
    if (!canMove()) return;
    if (!points.length) {
      const length = outline.getTotalLength();
      for (let d = 0; d < length; d += 3.4)
        points.push(outline.getPointAtLength(d));
      holder.append(canvas);
    }
    if (!holder.classList.contains("projecting")) {
      holder.classList.add("projecting");
      started = performance.now();
      angle = tilt = 0;
    }
    targetX = x;
    targetY = y;
    if (!frame) frame = requestAnimationFrame(paint);
  }
  function end() {
    holder.classList.remove("projecting");
    cancelAnimationFrame(frame);
    frame = 0;
  }
  card.addEventListener("pointermove", (e) => {
    if (e.pointerType === "touch") return;
    const r = card.getBoundingClientRect();
    start(
      -0.38 + ((e.clientX - r.left) / r.width - 0.5) * 1.15,
      0.23 + ((e.clientY - r.top) / r.height - 0.5) * 0.76,
    );
  });
  card.addEventListener("focus", () => {
    if (card.matches(":focus-visible")) start(-0.44, 0.2);
  });
  card.addEventListener("pointerleave", end);
  card.addEventListener("blur", end);
  card.addEventListener("click", end);
  return end;
}
