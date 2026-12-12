package modinfo

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

const (
	// RouteTree 是 TanStack Router 生成的路由树，路由的父子关系以它为准。
	RouteTree = "web/admin/src/routeTree.gen.ts"
	// RoutesDir 是后台的文件路由目录。
	RoutesDir   = "web/admin/src/routes/"
	routeImport = "./routes/"
)

// Owns 报告登记路径 p 是否覆盖 file：以 / 结尾的 p 是目录前缀，否则按路径段匹配（p 本身或它下面的文件），
// 不会把同级的 users-import.tsx 算进 users。
func Owns(p, file string) bool {
	if strings.HasSuffix(p, "/") {
		return strings.HasPrefix(file, p)
	}
	return file == p || strings.HasPrefix(file, p+"/")
}

// WebOwners 校验各模块的 web_paths 互不重叠（相同、上级、下级都不行），返回登记路径到模块的映射。
func WebOwners(manifests map[string]Manifest) (map[string]string, error) {
	owners := map[string]string{}
	for _, module := range slices.Sorted(maps.Keys(manifests)) {
		for _, p := range manifests[module].WebPaths {
			for _, other := range slices.Sorted(maps.Keys(owners)) {
				if owner := owners[other]; owner != module && (Owns(other, p) || Owns(p, other)) {
					return nil, fmt.Errorf("web path %s（%s）与 %s（%s）重叠：一个文件只能归一个模块，登记具体文件，"+
						"不要登记含有其他模块文件的目录", p, module, other, owner)
				}
			}
			owners[p] = module
		}
	}
	return owners, nil
}

// CheckWebPathsExist 要求每个登记路径至少覆盖 files 里的一个文件：写错或文件改名后，这一项什么都不覆盖，归属就静默丢了
// （删除模块时删不到，也推导不出依赖）。
func CheckWebPathsExist(owners map[string]string, files []string) error {
	for _, p := range slices.Sorted(maps.Keys(owners)) {
		if !slices.ContainsFunc(files, func(f string) bool { return Owns(p, f) }) {
			return fmt.Errorf("模块 %s 的 web path %s 没有对应的文件：改成实际的路径，或从 module.yaml 删掉", owners[p], p)
		}
	}
	return nil
}

// OwnerOf 是登记了 file 的模块，没有模块登记时为空。
func OwnerOf(owners map[string]string, file string) string {
	for p, module := range owners {
		if Owns(p, file) {
			return module
		}
	}
	return ""
}

var (
	routeImportRe = regexp.MustCompile(`(?m)^import \{ Route as (\w+) \} from '([^']+)'`)
	routeUpdateRe = regexp.MustCompile(`(?s)const (\w+) =\s+(\w+)\.update\(\{(.*?)\} as any\)`)
	routeParentRe = regexp.MustCompile(`getParentRoute: \(\) => (\w+)`)
	lazyImportRe  = regexp.MustCompile(`import\('(\./routes/[^']+)'\)`)
)

// RouteParents 从路由树读出每个路由文件的父路由文件（根路由的父为空），并核对路由树与 files 一致：
// RoutesDir 下的每个路由文件都在路由树里，路由树引用的文件都存在，每个路由都解析得出文件和父路由。
// 不一致说明路由树没有重新生成，按旧路由树推导会漏掉父子关系。仓库没有后台前端时返回空。
func RouteParents(src Source, files []string) (map[string]string, error) {
	present := map[string]bool{}
	var routes []string
	for _, f := range files {
		present[f] = true
		if isRouteFile(f) {
			routes = append(routes, f)
		}
	}
	if !present[RouteTree] {
		if len(routes) > 0 {
			return nil, fmt.Errorf("%s 不存在：在 web/admin 里运行 pnpm gen:routes", RouteTree)
		}
		return map[string]string{}, nil
	}
	tree, err := src.Read(RouteTree)
	if err != nil {
		return nil, err
	}
	stale := func(format string, args ...any) error {
		return fmt.Errorf("%s 与 %s 不一致（"+format+"）：在 web/admin 里运行 pnpm gen:routes", append([]any{RouteTree, RoutesDir}, args...)...)
	}
	resolve := func(spec string) (string, error) {
		if !strings.HasPrefix(spec, routeImport) {
			return "", fmt.Errorf("%s：无法解析路由文件 %s", RouteTree, spec)
		}
		base := RoutesDir + strings.TrimPrefix(spec, routeImport)
		for _, candidate := range []string{base, base + ".tsx", base + ".ts"} {
			if present[candidate] && isRouteFile(candidate) {
				return candidate, nil
			}
		}
		return "", stale("引用的 %s 不存在", spec)
	}
	imports := map[string]string{}
	covered := map[string]bool{}
	for _, m := range routeImportRe.FindAllStringSubmatch(tree, -1) {
		file, err := resolve(m[2])
		if err != nil {
			return nil, err
		}
		imports[m[1]] = file
		covered[file] = true
	}
	for _, m := range lazyImportRe.FindAllStringSubmatch(tree, -1) {
		file, err := resolve(m[1])
		if err != nil {
			return nil, err
		}
		covered[file] = true
	}
	for _, f := range routes {
		if !covered[f] {
			return nil, stale("缺少 %s；它不是路由的话，文件或所在目录以 - 开头命名，生成器会忽略它", f)
		}
	}
	root, ok := imports["rootRouteImport"]
	if !ok {
		return nil, fmt.Errorf("%s：没有根路由 rootRouteImport", RouteTree)
	}
	parents := map[string]string{root: ""}
	byConst := map[string]string{"rootRouteImport": root}
	type entry struct{ file, parent string }
	var entries []entry
	for _, m := range routeUpdateRe.FindAllStringSubmatch(tree, -1) {
		file, ok := imports[m[2]]
		if !ok {
			return nil, fmt.Errorf("%s：路由 %s 没有对应的文件 import（不支持只有 .lazy.tsx 的路由，路由要有主文件）", RouteTree, m[1])
		}
		parent := routeParentRe.FindStringSubmatch(m[3])
		if parent == nil {
			return nil, fmt.Errorf("%s：路由 %s 没有 getParentRoute", RouteTree, m[1])
		}
		byConst[m[1]] = file
		entries = append(entries, entry{file, parent[1]})
	}
	for _, e := range entries {
		parent, ok := byConst[e.parent]
		if !ok {
			return nil, fmt.Errorf("%s：%s 的父路由 %s 无法解析", RouteTree, e.file, e.parent)
		}
		parents[e.file] = parent
	}
	for _, file := range imports {
		if _, ok := parents[file]; !ok {
			return nil, fmt.Errorf("%s：路由文件 %s 没有出现在路由树里", RouteTree, file)
		}
	}
	return parents, nil
}

// isRouteFile 是生成器会收录的路由文件：RoutesDir 下的 .ts/.tsx，路径的任何一段都不以 - 开头（生成器默认的忽略前缀）。
func isRouteFile(f string) bool {
	if !strings.HasPrefix(f, RoutesDir) || (!strings.HasSuffix(f, ".tsx") && !strings.HasSuffix(f, ".ts")) {
		return false
	}
	for seg := range strings.SplitSeq(strings.TrimPrefix(f, RoutesDir), "/") {
		if strings.HasPrefix(seg, "-") {
			return false
		}
	}
	return true
}

// RouteDependencies 按路由嵌套推导模块依赖：一个路由文件向上最近的有主祖先路由属于另一个模块时，拥有它的模块依赖那个模块
// （删除宿主时连同挂在它下面的页面一起删，不留孤儿页面）。有主祖先下的每个路由都必须有主（包括夹在中间的无路径布局），
// 否则删除计划删不到它；因此只看最近的有主祖先就够了，更上层的依赖由闭包传递。
func RouteDependencies(parents map[string]string, owners map[string]string) (map[string][]string, error) {
	deps := map[string][]string{}
	for _, file := range slices.Sorted(maps.Keys(parents)) {
		ancestorOwner := ""
		for p := parents[file]; p != ""; p = parents[p] {
			if o := OwnerOf(owners, p); o != "" {
				ancestorOwner = o
				break
			}
		}
		if ancestorOwner == "" {
			continue
		}
		owner := OwnerOf(owners, file)
		if owner == "" {
			return nil, fmt.Errorf("路由 %s 挂在模块 %s 的路由下，但没有登记到任何模块的 web_paths："+
				"把它登记到提供它的模块的 module.yaml，删除模块时才删得到它", file, ancestorOwner)
		}
		if owner != ancestorOwner && !slices.Contains(deps[owner], ancestorOwner) {
			deps[owner] = append(deps[owner], ancestorOwner)
		}
	}
	return deps, nil
}
