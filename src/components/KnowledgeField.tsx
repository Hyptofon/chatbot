import { useEffect, useRef, type CSSProperties } from "react";
import "../styles/atmosphere.css";

// Original flowing contours; no presentation artwork, orbit paths or assets are reused.
const contours = [
  "M390 -60C610 115 1070 -40 1160 235S1110 615 1500 760",
  "M510 -75C690 125 1120 55 1220 300S1230 650 1510 720",
  "M800 -50C680 240 990 410 1010 595S840 775 1580 930",
  "M480 930C750 800 1120 860 1240 645S1470 410 1520 425",
];
const points = Array.from({ length: 15 }, (_, index) => ({
  x: 430 + ((index * 173) % 990),
  y: 40 + ((index * 137) % 790),
  size: index % 4 === 0 ? 1.8 : 1,
}));

export default function KnowledgeField({
  variant = "hero",
}: {
  variant?: "hero" | "chat";
}) {
  const element = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const field = element.current;
    if (!field) return;
    let visible = true;
    const sync = () =>
      field.classList.toggle("is-paused", !visible || document.hidden);
    const observer = new IntersectionObserver((entries) => {
      visible = entries[0].isIntersecting;
      sync();
    });
    observer.observe(field);
    document.addEventListener("visibilitychange", sync);
    return () => {
      observer.disconnect();
      document.removeEventListener("visibilitychange", sync);
    };
  }, []);
  return (
    <div
      ref={element}
      className={`knowledge-field knowledge-field--${variant}`}
      aria-hidden="true"
    >
      <div className="knowledge-field__wash" />
      <svg
        viewBox="0 0 1440 900"
        preserveAspectRatio="xMidYMid slice"
        fill="none"
      >
        <g className="knowledge-field__contours">
          {contours.map((path, index) => (
            <g key={path}>
              <path className="knowledge-field__line" d={path} />
              {index !== 2 && (
                <path
                  className={`knowledge-field__signal knowledge-field__signal--${index}`}
                  d={path}
                  pathLength="1000"
                />
              )}
            </g>
          ))}
        </g>
        <g>
          {points.map((point, index) => (
            <circle
              key={index}
              className="knowledge-field__point"
              cx={point.x}
              cy={point.y}
              r={point.size}
              style={
                {
                  "--field-delay": `${-index * 1.9}s`,
                  "--field-duration": `${9 + (index % 5) * 2}s`,
                } as CSSProperties
              }
            />
          ))}
        </g>
      </svg>
    </div>
  );
}
