/* One-time HexChat profile migration. GPL-2.0-or-later. */
#include "hexchat.h"
#include "cfgfiles.h"
#include <errno.h>
#include <string.h>
#include <sys/stat.h>

/* A theme installer can leave an otherwise empty hexchat directory.
 * Prefer a full profile, then the most recently edited settings. */
static char *
find_profile (void)
{
	char *paths[] = {
#ifdef WIN32
		g_build_filename (g_getenv ("APPDATA") ? g_getenv ("APPDATA") : g_get_user_config_dir (), "HexChat", NULL),
#else
		g_build_filename (g_get_user_config_dir (), "hexchat", NULL),
		g_build_filename (g_get_home_dir (), ".var", "app", "io.github.Hexchat", "config", "hexchat", NULL),
		g_build_filename (g_get_home_dir (), "snap", "hexchat", "current", ".config", "hexchat", NULL),
#endif
	};
	const char *files[] = { "hexchat.conf", "servlist.conf" };
	char *best = NULL;
	guint i, j, count, score = 0;
	time_t newest = 0, modified;

	for (i = 0; i < G_N_ELEMENTS (paths); ++i)
	{
		count = 0;
		modified = 0;
		for (j = 0; j < G_N_ELEMENTS (files); ++j)
		{
			GStatBuf st;
			char *file = g_build_filename (paths[i], files[j], NULL);
			if (!g_file_test (file, G_FILE_TEST_IS_SYMLINK) && g_stat (file, &st) == 0 && S_ISREG (st.st_mode))
			{
				count++;
				modified = MAX (modified, st.st_mtime);
			}
			g_free (file);
		}
		if (count > score || (count == score && count && modified > newest))
		{
			g_free (best);
			best = paths[i];
			score = count;
			newest = modified;
		}
		else
			g_free (paths[i]);
	}
	return best;
}

static gboolean
copy_profile (const char *from, const char *to, gboolean root, GError **error)
{
	GDir *dir = g_dir_open (from, 0, error);
	const char *name;
	gboolean ok = TRUE;
	if (!dir)
		return FALSE;

	while (ok && (name = g_dir_read_name (dir)))
	{
		char *src = g_build_filename (from, name, NULL);
		char *dst = g_build_filename (to, name, NULL);

		/* Do not autoload code, startup commands, downloads or links. */
		if (!g_file_test (src, G_FILE_TEST_IS_SYMLINK))
		{
			if (g_file_test (src, G_FILE_TEST_IS_DIR) &&
			    (!root || !strcmp (name, "logs") || !strcmp (name, "scrollback") ||
			     !strcmp (name, "sounds") || !strcmp (name, "certs") || !strcmp (name, "icons")))
			{
				if (g_mkdir (dst, 0700) != 0)
				{
					g_set_error_literal (error, G_FILE_ERROR, g_file_error_from_errno (errno), g_strerror (errno));
					ok = FALSE;
				}
				else
					ok = copy_profile (src, dst, FALSE, error);
			}
			else if (g_file_test (src, G_FILE_TEST_IS_REGULAR) &&
			         (!root || g_str_has_suffix (name, ".conf") || g_str_has_suffix (name, ".pem") ||
			          g_str_has_suffix (name, ".crt")))
			{
				GFile *in = g_file_new_for_path (src);
				GFile *out = g_file_new_for_path (dst);
				ok = g_file_copy (in, out, G_FILE_COPY_NOFOLLOW_SYMLINKS, NULL, NULL, NULL, error);
				if (ok)
					g_chmod (dst, 0600);
				g_object_unref (in);
				g_object_unref (out);
			}
		}
		g_free (src);
		g_free (dst);
	}
	g_dir_close (dir);
	return ok;
}

/* Publish the copy only when complete. Never merge into an existing profile. */
gboolean
import_hexchat_profile (void)
{
	char *from, *stage, *parent;
	GError *error = NULL;
	gboolean ok;

	/* -d/--cfgdir points to a user-managed profile. */
	if (xdir != NULL)
		return TRUE;
	if (g_file_test (get_xdir (), G_FILE_TEST_EXISTS))
		return TRUE;
	from = find_profile ();
	if (!from)
		return TRUE;
	parent = g_path_get_dirname (get_xdir ());
	stage = g_strconcat (get_xdir (), ".import-XXXXXX", NULL);
	ok = g_mkdir_with_parents (parent, 0700) == 0 && g_mkdtemp (stage) &&
	     copy_profile (from, stage, TRUE, &error) && g_rename (stage, get_xdir ()) == 0;
	if (ok)
		make_config_dirs ();
	else
		g_printerr ("HexCord could not import %s into %s: %s\n", from, stage,
		            error ? error->message : g_strerror (errno));
	g_clear_error (&error);
	g_free (from);
	g_free (parent);
	g_free (stage);
	return ok;
}
