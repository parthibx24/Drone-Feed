import { PanelTitle } from "../ui/Panel";
import type { Stat } from "../../utils/format";
import styles from "./StatsPanel.module.css";

/** "10.0m" → ["10.0", "m"]; values without a trailing unit come back whole. */
function splitUnit(value: string): [string, string] {
  const m = /^(.*\d)\s*([A-Za-z][A-Za-z/]*)$/.exec(value);
  return m ? [m[1], m[2]] : [value, ""];
}

function StatCard({ label, value }: Stat) {
  const [number, unit] = splitUnit(value);
  return (
    <div className={styles.card}>
      <span className={styles.label}>{label}</span>
      <span className={`${styles.value} ${value === "—" ? styles.empty : ""}`}>
        {number}
        {unit && <span className={styles.unit}>{unit}</span>}
      </span>
    </div>
  );
}

export function StatsPanel({ stats }: { stats: Stat[] }) {
  return (
    <div className={styles.section}>
      <PanelTitle className={styles.title}>Telemetry</PanelTitle>
      <div className={styles.grid}>
        {stats.map((stat) => (
          <StatCard key={stat.label} {...stat} />
        ))}
      </div>
    </div>
  );
}
