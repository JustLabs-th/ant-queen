"use client";

export type MachineGoal = "monitor" | "engine" | "manage";

const goals: { id: MachineGoal; title: string; detail: string }[] = [
  {
    id: "monitor",
    title: "Monitor GPU",
    detail: "Needs an SSH account that can read CPU, memory and GPU. Nothing is run or changed.",
  },
  {
    id: "engine",
    title: "Connect running engine",
    detail: "Also needs the engine's port and API key. Queen can call it, but cannot stop it.",
  },
  {
    id: "manage",
    title: "Manage model services",
    detail:
      "Also needs a start and stop profile approved by the controller's operator. You get the request to send them after saving.",
  },
];

/** What the machine is being added for, with the access each choice needs, before any details. */
export function MachineGoalChoice({
  value,
  onChange,
}: {
  value: MachineGoal;
  onChange: (goal: MachineGoal) => void;
}) {
  return (
    <fieldset className="stack goal-choice">
      <legend>What do you want to do with this machine?</legend>
      {goals.map((goal) => (
        <label className="option" key={goal.id}>
          <input
            type="radio"
            name="machine-goal"
            checked={value === goal.id}
            onChange={() => onChange(goal.id)}
          />
          <span>
            <strong>{goal.title}</strong>
            <small>{goal.detail}</small>
          </span>
        </label>
      ))}
    </fieldset>
  );
}
