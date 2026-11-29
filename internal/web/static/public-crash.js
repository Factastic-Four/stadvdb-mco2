document.addEventListener("htmx:beforeSwap", function (event) {
  if (event.detail.target.id === "crash-result") {
    event.detail.shouldSwap = true;
    event.detail.isError = false;
  }
});
