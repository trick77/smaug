// Statistics: how much is logged, and how the hub itself is doing.
import { usePageTitle } from "../router";

export function StatisticsPage() {
  usePageTitle("Statistics");
  return <h1 className="title">Statistics</h1>;
}
