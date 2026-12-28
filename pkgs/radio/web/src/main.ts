import { mount } from "svelte";
import "./app.css";
import App from "./App.svelte";
import { applySeedColor, DEFAULT_SEED } from "$lib/md3";

applySeedColor(DEFAULT_SEED);

const target = document.getElementById("app");
if (target) {
  mount(App, { target });
}
