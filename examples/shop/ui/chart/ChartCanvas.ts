import type { Mount, Props, Update } from "./ChartCanvas.props";

// The server draws the chart as SVG. The island finds the SVG and its parts
// by data attributes and does not draw: it adds the tooltip, the highlight
// of the active category and keyboard focus. A morph keeps the tabindex and
// the data-active marks (data-preserve-attr), and update marks the parts of
// a new drawing again.
//
//   [data-chart-box]          the box of the drawing
//   svg[data-chart-svg]       the drawing, role img
//   [data-chart-band="i"]     the column of category i
//   [data-chart-point="i"]    a bar or dot of category i

// State is what one mounted chart keeps between a mount and an update.
type State = { props: Props; active: number; apply: () => void };
const states = new WeakMap<HTMLElement, State>();

const svgOf = (box: HTMLElement): SVGSVGElement | null => box.querySelector<SVGSVGElement>("svg[data-chart-svg]");

const bands = (box: HTMLElement): SVGRectElement[] => [...box.querySelectorAll<SVGRectElement>("[data-chart-band]")];

// The box finds its SVG again at each event: a morph can put a new one in.
const mount: Mount = (root, props, ctx) => {
  const box = root.closest<HTMLElement>("[data-chart-box]");
  if (!box) throw new Error("the island is not in the box of a chart");

  const tooltip = root.appendChild(document.createElement("div"));
  tooltip.className = props.tooltipClass;
  tooltip.hidden = true;
  tooltip.setAttribute("role", "status");

  const state: State = { props, active: -1, apply: () => {} };
  states.set(root, state);

  state.apply = (): void => {
    const { categories, series } = state.props;
    const svg = svgOf(box);
    if (svg && svg.getAttribute("tabindex") !== "0") svg.setAttribute("tabindex", "0");
    const all = bands(box);
    if (state.active >= Math.min(categories.length, all.length)) state.active = -1;
    const active = String(state.active);
    for (const part of box.querySelectorAll("[data-chart-band], [data-chart-point]")) {
      const index = part.getAttribute("data-chart-band") ?? part.getAttribute("data-chart-point");
      part.toggleAttribute("data-active", index === active);
    }
    const band = all[state.active];
    if (!band || !svg) {
      tooltip.hidden = true;
      return;
    }
    const numbers = new Intl.NumberFormat(document.documentElement.lang || undefined);
    tooltip.replaceChildren();
    tooltip.appendChild(document.createElement("strong")).textContent = categories[state.active];
    for (const s of series) {
      const row = tooltip.appendChild(document.createElement("div"));
      row.textContent = `${s.name}: ${numbers.format(s.values[state.active] ?? 0)}`;
    }
    // The tooltip follows the active band across the width of the box.
    const center = band.x.baseVal.value + band.width.baseVal.value / 2;
    tooltip.style.left = `${(center / svg.viewBox.baseVal.width) * 100}%`;
    tooltip.hidden = false;
  };

  const setActive = (index: number): void => {
    const count = Math.min(state.props.categories.length, bands(box).length);
    const next = index < 0 || count === 0 ? -1 : Math.min(index, count - 1);
    if (next === state.active) return;
    state.active = next;
    state.apply();
  };

  // bandAt returns the category under a pointer, or -1.
  const bandAt = (clientX: number): number => {
    const svg = svgOf(box);
    if (!svg) return -1;
    const rect = svg.getBoundingClientRect();
    if (rect.width === 0) return -1;
    const x = ((clientX - rect.left) / rect.width) * svg.viewBox.baseVal.width;
    return bands(box).findIndex((b) => x >= b.x.baseVal.value && x < b.x.baseVal.value + b.width.baseVal.value);
  };

  const listen = { signal: ctx.abort };
  box.addEventListener("pointermove", (event) => setActive(bandAt(event.clientX)), listen);
  box.addEventListener("pointerleave", () => setActive(-1), listen);
  box.addEventListener("focusout", () => setActive(-1), listen);
  box.addEventListener(
    "keydown",
    (event) => {
      if (!(event.target instanceof SVGSVGElement) || !event.target.hasAttribute("data-chart-svg")) return;
      const last = Math.min(state.props.categories.length, bands(box).length) - 1;
      switch (event.key) {
        case "ArrowRight":
          setActive(Math.min(state.active + 1, last));
          break;
        case "ArrowLeft":
          setActive(state.active <= 0 ? 0 : state.active - 1);
          break;
        case "Home":
          setActive(0);
          break;
        case "End":
          setActive(last);
          break;
        case "Escape":
          setActive(-1);
          break;
        default:
          return;
      }
      event.preventDefault();
    },
    listen,
  );
  state.apply();

  // The cleanup gives the server markup back as the server wrote it.
  return () => {
    states.delete(root);
    svgOf(box)?.removeAttribute("tabindex");
    for (const part of box.querySelectorAll("[data-active]")) part.removeAttribute("data-active");
    root.replaceChildren();
  };
};

export default mount;

// New data from the server: the morph put the new drawing in the box. The
// island marks the active category of the new drawing and keeps it.
export const update: Update = (props, root) => {
  const state = states.get(root);
  if (!state) return;
  state.props = props;
  state.apply();
};
