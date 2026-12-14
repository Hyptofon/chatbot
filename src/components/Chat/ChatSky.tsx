import { memo, useEffect, useRef } from "react";
import KnowledgeArch from "../KnowledgeArch";

// The two halves of the wave meet at the gate. Keep all motion confined to
// the empty state so incoming tokens never redraw the illustration.
export const ChatSky = memo(function ChatSky() {
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const layer = ref.current!;
    const target = layer.closest<HTMLElement>(".cb-main")!;
    const motion = matchMedia("(prefers-reduced-motion: reduce)");
    const reset = () => {
      layer.style.removeProperty("--east");
      layer.style.removeProperty("--north");
    };
    const steer = (e: PointerEvent) => {
      if (
        motion.matches ||
        e.pointerType === "touch" ||
        document.body.classList.contains("still")
      )
        return;
      const box = target.getBoundingClientRect();
      layer.style.setProperty(
        "--east",
        String((e.clientX - box.left) / box.width - 0.5),
      );
      layer.style.setProperty(
        "--north",
        String((e.clientY - box.top) / box.height - 0.5),
      );
    };
    target.addEventListener("pointermove", steer);
    target.addEventListener("pointerleave", reset);
    return () => {
      target.removeEventListener("pointermove", steer);
      target.removeEventListener("pointerleave", reset);
    };
  }, []);
  return (
    <div ref={ref} aria-hidden="true" className="cb-sky">
      <svg
        className="cb-tide"
        viewBox="0 0 1000 230"
        fill="none"
        preserveAspectRatio="none"
      >
        {Array.from({ length: 31 }, (_, i) => {
          const t = i / 30 - 0.5;
          const d = `M-20 ${120 + t * 130}C180 ${-55 - t * 140} 230 ${225 + t * 65} 405 ${135 + t * 65} S640 ${25 - t * 200} 768 128 S920 ${230 + t * 120} 1030 ${50 + t * 185}`;
          return (
            <g key={i}>
              <path
                d={d}
                vectorEffect="non-scaling-stroke"
                stroke="currentColor"
                strokeWidth={i % 5 === 0 ? 1 : 0.65}
                opacity={0.39 - Math.abs(t) * 0.46}
              />
              {i % 5 === 0 && (
                <path
                  className="cb-tide-light"
                  d={d}
                  pathLength="1000"
                  stroke="var(--cb-accent)"
                  strokeWidth="1.4"
                  strokeLinecap="round"
                  strokeDasharray="1 21 1 56 6 132"
                  style={{ animationDelay: -i + "s" }}
                />
              )}
            </g>
          );
        })}
      </svg>
      <div className="cb-gate">
        <KnowledgeArch compact />
        <svg className="cb-gate-orbit" viewBox="0 0 240 190" fill="none">
          <path
            d="M22 101C-32 218 289 96 214 63"
            stroke="currentColor"
            strokeOpacity=".6"
            strokeWidth=".7"
          />
          <path
            className="cb-orbit-light"
            d="M22 101C-32 218 289 96 214 63"
            pathLength="100"
            stroke="currentColor"
            strokeLinecap="round"
            strokeDasharray="1 99"
            strokeWidth="3"
          />
        </svg>
      </div>
    </div>
  );
});
