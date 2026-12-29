#define _GNU_SOURCE

#include <dlfcn.h>
#include <stddef.h>
#include <xkbcommon/xkbcommon.h>

/*
 * Guard against Chromium/CEF Ozone-Wayland calling libxkbcommon state helpers
 * with a NULL xkb_state/xkb_keymap when wl_keyboard::modifiers arrives before
 * wl_keyboard::keymap has finished initializing.
 */

static void *resolve_next(void **slot, const char *symbol) {
  void *fn = __atomic_load_n(slot, __ATOMIC_ACQUIRE);
  if (!fn) {
    fn = dlsym(RTLD_NEXT, symbol);
    __atomic_store_n(slot, fn, __ATOMIC_RELEASE);
  }
  return fn;
}

#define RESOLVE_REAL(ret_type, name, args)                                     \
  static void *real_ptr = NULL;                                                \
  ret_type (*real_fn) args =                                                   \
      (ret_type(*) args)resolve_next(&real_ptr, #name);

enum xkb_state_component xkb_state_update_mask(
    struct xkb_state *state,
    xkb_mod_mask_t depressed_mods,
    xkb_mod_mask_t latched_mods,
    xkb_mod_mask_t locked_mods,
    xkb_layout_index_t depressed_layout,
    xkb_layout_index_t latched_layout,
    xkb_layout_index_t locked_layout) {
  if (!state) {
    return 0;
  }
  RESOLVE_REAL(enum xkb_state_component, xkb_state_update_mask,
               (struct xkb_state *, xkb_mod_mask_t, xkb_mod_mask_t,
                xkb_mod_mask_t, xkb_layout_index_t, xkb_layout_index_t,
                xkb_layout_index_t));
  if (!real_fn) {
    return 0;
  }
  return real_fn(state, depressed_mods, latched_mods, locked_mods,
                 depressed_layout, latched_layout, locked_layout);
}

struct xkb_keymap *xkb_state_get_keymap(struct xkb_state *state) {
  if (!state) {
    return NULL;
  }
  RESOLVE_REAL(struct xkb_keymap *, xkb_state_get_keymap,
               (struct xkb_state *));
  if (!real_fn) {
    return NULL;
  }
  return real_fn(state);
}

xkb_mod_index_t xkb_keymap_num_mods(struct xkb_keymap *keymap) {
  if (!keymap) {
    return 0;
  }
  RESOLVE_REAL(xkb_mod_index_t, xkb_keymap_num_mods, (struct xkb_keymap *));
  if (!real_fn) {
    return 0;
  }
  return real_fn(keymap);
}

int xkb_state_mod_index_is_active(struct xkb_state *state,
                                  xkb_mod_index_t idx,
                                  enum xkb_state_component type) {
  if (!state) {
    return 0;
  }
  RESOLVE_REAL(int, xkb_state_mod_index_is_active,
               (struct xkb_state *, xkb_mod_index_t, enum xkb_state_component));
  if (!real_fn) {
    return 0;
  }
  return real_fn(state, idx, type);
}

int xkb_state_key_get_syms(struct xkb_state *state,
                           xkb_keycode_t key,
                           const xkb_keysym_t **syms_out) {
  if (!state) {
    if (syms_out) {
      *syms_out = NULL;
    }
    return 0;
  }
  RESOLVE_REAL(int, xkb_state_key_get_syms,
               (struct xkb_state *, xkb_keycode_t, const xkb_keysym_t **));
  if (!real_fn) {
    if (syms_out) {
      *syms_out = NULL;
    }
    return 0;
  }
  return real_fn(state, key, syms_out);
}

xkb_keysym_t xkb_state_key_get_one_sym(struct xkb_state *state,
                                       xkb_keycode_t key) {
  if (!state) {
    return XKB_KEY_NoSymbol;
  }
  RESOLVE_REAL(xkb_keysym_t, xkb_state_key_get_one_sym,
               (struct xkb_state *, xkb_keycode_t));
  if (!real_fn) {
    return XKB_KEY_NoSymbol;
  }
  return real_fn(state, key);
}

uint32_t xkb_state_key_get_utf32(struct xkb_state *state,
                                     xkb_keycode_t key) {
  if (!state) {
    return 0;
  }
  RESOLVE_REAL(uint32_t, xkb_state_key_get_utf32,
               (struct xkb_state *, xkb_keycode_t));
  if (!real_fn) {
    return 0;
  }
  return real_fn(state, key);
}
