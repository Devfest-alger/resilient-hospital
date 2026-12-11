// Everything not permitted here is denied.

@id("read-with-permission")
permit (principal, action == Action::"read", resource)
when {
  ["hospital"].contains(principal.type) &&
  context has permission &&
  context.permission.issuer == resource.holder &&
  context.permission.receiver == principal &&
  context.permission.file == resource &&
  context.permission.issued_at <= context.now &&
  context.now < context.permission.expires_at
};
