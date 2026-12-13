// Placeholder UI until the React app arrives (C1): who is signed in, the
// licence state, and sign-out.
(async function () {
  const $ = (id) => document.getElementById(id);
  const resp = await fetch("/api/v1/me", { credentials: "same-origin" });
  $("status").hidden = true;
  if (resp.status === 401) {
    $("signed-out").hidden = false;
    return;
  }
  if (!resp.ok) {
    $("status").hidden = false;
    $("status").textContent = "The console could not load your session (" + resp.status + ").";
    return;
  }
  const me = await resp.json();
  $("who").textContent = me.name ? me.name + " <" + me.email + ">" : me.email;
  $("role").textContent = me.role;
  $("license").textContent = me.license.state === "none" ? "free core" : me.license.state + (me.license.plan ? " (" + me.license.plan + ")" : "");
  $("version").textContent = me.version;
  $("signed-in").hidden = false;
  $("logout").addEventListener("click", async () => {
    await fetch("/auth/logout", { method: "POST", headers: { "X-CSRF-Token": me.csrf }, credentials: "same-origin" });
    location.reload();
  });
})();
