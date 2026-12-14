import "../styles/arch.css";

export default function KnowledgeArch({
  compact = false,
}: {
  compact?: boolean;
}) {
  const id = compact ? "chat-arch" : "hero-arch";
  const paint = (name: string) => "url(#" + id + "-" + name + ")";
  const count = compact ? 6 : 12;
  return (
    <div className="arch-scene" aria-hidden="true">
      <svg className="arch-svg" viewBox="0 0 560 550" fill="none">
        <defs>
          <linearGradient id={id + "-rim"} x2=".8" y2="1">
            <stop stopColor="#d4fcff" />
            <stop offset=".24" stopColor="#67c3ff" />
            <stop offset=".55" stopColor="#477fff" />
            <stop offset="1" stopColor="#102558" />
          </linearGradient>
          <linearGradient id={id + "-sky"} x2="0" y2="1">
            <stop stopColor="#091636" />
            <stop offset=".52" stopColor="#20499c" />
            <stop offset=".84" stopColor="#89dcff" />
            <stop offset="1" stopColor="#ecfdff" />
          </linearGradient>
          <linearGradient id={id + "-step"}>
            <stop stopColor="#2246a0" />
            <stop offset=".48" stopColor="#9eeaff" />
            <stop offset="1" stopColor="#2246a0" />
          </linearGradient>
          <radialGradient id={id + "-halo"}>
            <stop stopColor="#80ecff" stopOpacity=".75" />
            <stop offset="1" stopColor="#306bff" stopOpacity="0" />
          </radialGradient>
          <pattern
            id={id + "-windows"}
            width="11"
            height="16"
            patternUnits="userSpaceOnUse"
          >
            <path d="M2 13V6a2 2 0 0 1 4 0v7" fill="#82ceff" />
          </pattern>
        </defs>
        <circle cx="271" cy="263" r="263" fill={paint("halo")} opacity=".38" />
        <g stroke="#7ebdff" strokeWidth=".7">
          <circle cx="280" cy="265" r="239" opacity=".32" />
          <circle
            cx="280"
            cy="265"
            r="256"
            strokeDasharray="1 7"
            opacity=".55"
          />
          <path
            d="M0 438H560M280 0v540M36 265h490"
            strokeDasharray="3 6"
            opacity=".4"
          />
          <path d="M60 105h20m-10-10v20M479 425h20m-10-10v20M118 465h-16l21-19m300 19h16l-21-19" />
        </g>
        <g className="arch-survey">
          <circle cx="280" cy="26" r="4" fill="#c1faff" />
          <path d="M280 10v32" stroke="#80bfff" />
        </g>
        {/* Offset ribs give the outer vault depth. */}
        {Array.from({ length: count }, (_, i) => {
          const t = 1 - i / count;
          return (
            <path
              key={i}
              d="M91 438V235a164 164 0 0 1 328 0v203Z"
              transform={`translate(${58 * t} ${-39 * t})`}
              fill="#102856"
              stroke="#619aff"
              strokeOpacity={0.36 + 0.36 * t}
            />
          );
        })}
        <path d="M91 438V235a164 164 0 0 1 328 0v203" fill="#0a1936" />
        {Array.from({ length: count }, (_, i) => {
          const r = 164 - (69 * i) / count;
          return (
            <path
              key={i}
              d={`M${255 - r} 438V235a${r} ${r} 0 0 1 ${2 * r} 0v203`}
              stroke={paint("rim")}
              strokeWidth={69 / count + 0.3}
              opacity={1 - (0.8 * i) / count}
            />
          );
        })}
        <path
          d="M160 438V235a95 95 0 0 1 190 0v203"
          className="portal-sky"
          fill={paint("sky")}
          stroke="#80cdff"
        />
        <circle cx="255" cy="273" r="126" fill={paint("halo")} />
        <g className="arch-moon">
          <circle
            cx="255"
            cy="273"
            r="61"
            stroke="#b5eaff"
            opacity=".55"
            strokeWidth=".7"
          />
          <circle
            className="moon-disc"
            cx="255"
            cy="273"
            r="48"
            fill="#e1fbff"
          />
        </g>
        <g fill="#d8fbff">
          <path d="M211 233l2 10 9 2-9 2-2 10-2-10-9-2 9-2Zm83-65 1 7 7 1-7 1-1 7-1-7-7-1 7-1Z" />
          {Array.from({ length: compact ? 0 : 32 }, (_, i) => (
            <circle
              key={i}
              cx={186 + ((i * 37) % 139)}
              cy={183 + ((i * 47) % 130)}
              r={i % 4 === 0 ? 1.25 : 0.65}
            />
          ))}
        </g>
        {/* A miniature academic skyline, framed by the opening. */}
        <path d="M160 344l27-17 33 9 58-19 33 12 39-21v95H160" fill="#447ecd" />
        <path d="M160 351l38-19 30 19 45-12 41-3 36 17v52H160" fill="#234998" />
        <g className="clocktower" fill="#102865">
          <path d="M160 362h190v53H160zM160 360l12-15h166l12 15ZM228 348h54v52h-54zM224 345l31-20 31 20Zm14-15v-43h34v43Zm-3-45q0-17 15-23l5-24 5 24q15 6 15 23Z" />
          <path
            d="M255 228v40M235 289h40M226 349h58M160 365h190"
            stroke="#132960"
            strokeWidth="2"
          />
          <circle cx="255" cy="306" r="10" fill="#b5eaff" />
          <path d="M255 299v7l5 3" stroke="#102865" strokeWidth="2" />
          <path
            d="M161 367h65v32h-65zm123 0h65v32h-65z"
            fill={paint("windows")}
          />
          <path d="M244 401v-27a11 11 0 0 1 22 0v27" fill="#e4fcff" />
          <path
            d="M232 357v40m6 0v-40m34 0v40m6 0v-40"
            stroke="#659ce9"
            strokeWidth="3"
          />
        </g>
        <path d="M160 403h190v35H160Z" fill="#132b5a" />
        {Array.from({ length: 14 }, (_, i) => {
          const t = i / 13,
            w = 23 + 123 * t * t,
            y = 399 + 117 * t * t;
          return (
            <path
              key={i}
              d={`M${255 - w} ${y}h${w * 2}v${4 + 18 * t}H${255 - w}Z`}
              fill="#0c1d44"
              stroke="none"
            />
          );
        })}
        {Array.from({ length: 14 }, (_, i) => {
          const t = i / 13,
            w = 23 + 123 * t * t,
            y = 399 + 117 * t * t;
          return (
            <path
              key={i}
              d={`M${255 - w} ${y}h${w * 2}v${1 + 3 * t}h${-2 * w}Z`}
              className="stair"
              style={{ animationDelay: i * 0.12 + "s" }}
              fill={paint("step")}
              opacity={1 - 0.7 * t}
            />
          );
        })}
        <path
          d="M91 438V235a164 164 0 0 1 328 0v203"
          stroke="#baf6ff"
          strokeWidth="1.4"
          pathLength="100"
          className="arch-glint"
        />
      </svg>
    </div>
  );
}
