#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/types.h>

static void log_tool(const char *name) {
	const char *path = getenv("PANEMUX_COLLECT_BENCH_COUNT_LOG");
	if (path == NULL || *path == '\0') return;
	FILE *f = fopen(path, "a");
	if (f == NULL) return;
	fprintf(f, "%s\n", name);
	fclose(f);
}

static const char *base(const char *path) {
	const char *slash = strrchr(path, '/');
	return slash == NULL ? path : slash + 1;
}

static int copy_file(const char *path) {
	FILE *f = fopen(path, "r");
	if (f == NULL) return 0;
	char buf[4096];
	size_t n;
	while ((n = fread(buf, 1, sizeof buf, f)) > 0) fwrite(buf, 1, n, stdout);
	fclose(f);
	return 0;
}

static int print_pid_row(const char *path, const char *pid) {
	FILE *f = fopen(path, "r");
	if (f == NULL) return 0;
	char *line = NULL;
	size_t cap = 0;
	ssize_t n;
	int found = 0;
	while ((n = getline(&line, &cap, f)) >= 0) {
		char *space = strchr(line, ' ');
		if (space == NULL) continue;
		*space = '\0';
		if (strcmp(line, pid) == 0) {
			fputs(space + 1, stdout);
			found = 1;
			break;
		}
	}
	free(line);
	fclose(f);
	return found;
}


static int pid_in_list(const char *list, const char *pid) {
	size_t n = strlen(pid);
	const char *p = list;
	while (*p != '\0') {
		const char *end = strchr(p, ',');
		size_t len = end == NULL ? strlen(p) : (size_t)(end - p);
		if (len == n && strncmp(p, pid, n) == 0) return 1;
		if (end == NULL) break;
		p = end + 1;
	}
	return 0;
}

static int print_pid_rows(const char *path, const char *pids) {
	FILE *f = fopen(path, "r");
	if (f == NULL) return 0;
	char *line = NULL;
	size_t cap = 0;
	ssize_t n;
	while ((n = getline(&line, &cap, f)) >= 0) {
		char *space = strchr(line, ' ');
		if (space == NULL) continue;
		*space = '\0';
		if (pid_in_list(pids, line)) {
			*space = ' ';
			fputs(line, stdout);
		}
	}
	free(line);
	fclose(f);
	return 0;
}

static void data_path(char *out, size_t size, const char *name) {
	const char *dir = getenv("PANEMUX_COLLECT_BENCH_DATA");
	if (dir == NULL) dir = "";
	snprintf(out, size, "%s/%s", dir, name);
}

static int fake_ps(int argc, char **argv) {
	char path[4096];
	if (argc >= 5 && strcmp(argv[1], "-U") == 0 && strcmp(argv[3], "-o") == 0) {
		const char *file = NULL;
		if (strcmp(argv[4], "pid=,ppid=,command=") == 0) file = "ps-ppid";
		else if (strcmp(argv[4], "pid=,etime=,command=") == 0) file = "ps-etime";
		else if (strcmp(argv[4], "pid=,command=") == 0) file = "ps-command";
		else if (strcmp(argv[4], "pid=") == 0) file = "ps-pids";
		else if (strcmp(argv[4], "pid=,comm=") == 0) file = "ps-comm";
		if (file == NULL) return 1;
		data_path(path, sizeof path, file);
		return copy_file(path);
	}
	if (argc >= 5 && strcmp(argv[1], "-p") == 0 && strcmp(argv[3], "-o") == 0) {
		const char *file = NULL;
		if (strcmp(argv[4], "comm=") == 0) file = "ps-per-comm";
		else if (strcmp(argv[4], "command=") == 0) file = "ps-per-command";
		else if (strcmp(argv[4], "pid=,command=") == 0) {
			data_path(path, sizeof path, "ps-per-command");
			return print_pid_rows(path, argv[2]);
		}
		if (file == NULL) return 1;
		data_path(path, sizeof path, file);
		return print_pid_row(path, argv[2]) ? 0 : 1;
	}
	if (argc >= 6 && strcmp(argv[1], "-E") == 0 && strcmp(argv[2], "-p") == 0 &&
		strcmp(argv[4], "-o") == 0) {
		data_path(path, sizeof path, "ps-per-full");
		if (strcmp(argv[5], "pid=,command=") == 0) return print_pid_rows(path, argv[3]);
		if (strcmp(argv[5], "command=") == 0) return print_pid_row(path, argv[3]) ? 0 : 1;
	}
	return 1;
}

static int fake_lsof(int argc, char **argv) {
	const char *file = "lsof-open";
	for (int i = 1; i < argc; i++) {
		if (strcmp(argv[i], "cwd") == 0) file = "lsof-cwd";
	}
	char path[4096];
	data_path(path, sizeof path, file);
	return copy_file(path);
}

int main(int argc, char **argv) {
	const char *tool = base(argv[0]);
	log_tool(tool);
	if (strcmp(tool, "uname") == 0) {
		const char *shape = getenv("PANEMUX_COLLECT_BENCH_UNAME");
		puts(shape != NULL && *shape != '\0' ? shape : "Darwin");
		return 0;
	}
	if (strcmp(tool, "tmux") == 0) return 0;
	if (strcmp(tool, "ps") == 0) return fake_ps(argc, argv);
	if (strcmp(tool, "lsof") == 0) return fake_lsof(argc, argv);
	return 1;
}
