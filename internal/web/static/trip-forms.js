(function () {
  var QUERY_FIELDS = ["isolation", "hold_ms"];
  var NUMBER_FIELDS = ["taxi_type", "pu_location_id", "fare_amount"];
  var pendingBody = "{}";

  function toObject(parameters) {
    var fields = {};
    parameters.forEach(function (value, key) {
      fields[key] = value;
    });
    return fields;
  }

  function takeQuery(fields) {
    var pairs = [];
    QUERY_FIELDS.forEach(function (name) {
      if (fields[name] !== undefined && fields[name] !== "") {
        pairs.push(name + "=" + encodeURIComponent(fields[name]));
      }
      delete fields[name];
    });
    return pairs.length ? "?" + pairs.join("&") : "";
  }

  function takeTripId(path, fields) {
    if (fields.trip_id === undefined) {
      return path;
    }
    var withId = path.replace("{id}", encodeURIComponent(fields.trip_id));
    delete fields.trip_id;
    return withId;
  }

  function pickEditedField(fields) {
    if (fields.field === undefined) {
      return fields;
    }
    var edited = {};
    edited[fields.field] = fields.value;
    return edited;
  }

  function withNumbers(fields) {
    NUMBER_FIELDS.forEach(function (name) {
      if (fields[name] !== undefined && fields[name] !== "") {
        fields[name] = Number(fields[name]);
      }
    });
    return fields;
  }

  function buildRequest(path, parameters) {
    var fields = toObject(parameters);
    var query = takeQuery(fields);
    var finalPath = takeTripId(path, fields) + query;
    var body = withNumbers(pickEditedField(fields));
    return { path: finalPath, body: JSON.stringify(body) };
  }

  function prettyPrint(detail) {
    var type = detail.xhr.getResponseHeader("Content-Type") || "";
    if (type.indexOf("application/json") === -1) {
      return;
    }
    detail.shouldSwap = true;
    detail.isError = false;
    try {
      detail.serverResponse = JSON.stringify(JSON.parse(detail.serverResponse), null, 2);
    } catch (ignored) {
      return;
    }
  }

  function missingIsolation(detail) {
    var isTripCall = detail.path.indexOf("/api/trips") === 0;
    return isTripCall && !detail.parameters.isolation;
  }

  function refuse(event) {
    event.preventDefault();
    var select = document.getElementById("isolation");
    if (select) {
      (select.tomselect || select).focus();
    }
    if (event.detail.target) {
      event.detail.target.textContent = "Choose an isolation level first.";
    }
  }

  function onConfigRequest(event) {
    var detail = event.detail;
    if (missingIsolation(detail)) {
      refuse(event);
      return;
    }
    var request = buildRequest(detail.path, detail.parameters);
    detail.path = request.path;
    detail.headers["Content-Type"] = "application/json";
    pendingBody = request.body;
  }

  var extension = {
    onEvent: function (name, event) {
      if (name === "htmx:configRequest") {
        onConfigRequest(event);
      }
      if (name === "htmx:beforeSwap") {
        prettyPrint(event.detail);
      }
      return true;
    },
    encodeParameters: function () {
      return pendingBody;
    },
  };

  if (typeof htmx !== "undefined") {
    htmx.defineExtension("trip-forms", extension);
  }
  if (typeof module !== "undefined") {
    module.exports = { buildRequest: buildRequest, extension: extension };
  }
})();
