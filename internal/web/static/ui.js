(function () {
  function enhanceSelect(select) {
    select.classList.remove("form-select");
    new TomSelect(select, {
      controlInput: null,
      allowEmptyOption: true,
      dropdownParent: "body",
    });
  }

  function isInvalid(form) {
    if (!form) {
      return false;
    }
    var invalid = !form.checkValidity();
    form.classList.toggle("was-validated", invalid);
    return invalid;
  }

  function askToConfirm(question, onAccept) {
    var element = document.getElementById("confirm-modal");
    var modal = bootstrap.Modal.getOrCreateInstance(element);
    element.querySelector(".modal-body").textContent = question;
    element.querySelector("[data-accept]").onclick = function () {
      modal.hide();
      onAccept();
    };
    modal.show();
  }

  function onConfirm(event) {
    var detail = event.detail;
    if (detail.verb !== "get" && isInvalid(detail.elt.closest("form"))) {
      event.preventDefault();
      return;
    }
    if (detail.question) {
      event.preventDefault();
      askToConfirm(detail.question, function () {
        detail.issueRequest(true);
      });
    }
  }

  document.addEventListener("DOMContentLoaded", function () {
    if (window.TomSelect) {
      document.querySelectorAll("select").forEach(enhanceSelect);
    }
    if (window.bootstrap) {
      document.body.addEventListener("htmx:confirm", onConfirm);
    }
  });
})();
