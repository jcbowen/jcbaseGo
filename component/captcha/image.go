package captcha

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

// 图像尺寸常量
const (
	bgWidth    = 320 // 底图宽度（像素）
	bgHeight   = 160 // 底图高度（像素）
	pieceSize  = 44  // 拼图块方形部分边长（像素）
	knobRadius = 9   // 拼图块凸起/凹陷圆半径（像素）
)

// 拼图块画布尺寸：方形部分左右各留出凸起（右）与凹陷（左）的圆半径
// 拼图缺口位置约束：保证裁切区域完整落在底图内且拖拽起点与终点有足够距离
const (
	puzzleWidth = pieceSize + knobRadius*2
	gapXMin     = 70
	gapXMax     = bgWidth - puzzleWidth - 30
	gapYMin     = 16
	gapYMax     = bgHeight - pieceSize - 16
)

// 诱饵阴影参数：与真缺口同形状、同尺寸、同深浅，但强制异行（垂直不重叠）——
// 真缺口永远在拼图滑动的行上，人眼按行即可分辨，避免同行双阴影对真人的干扰
const (
	decoyXMin   = puzzleWidth + 8 // 诱饵左边界下限：避开拼图块初始覆盖区，保证开局可见
	decoyMargin = 8               // 诱饵距底图边缘的最小间距（像素）
)

// challengeImage 单次挑战生成的图像产物
type challengeImage struct {
	background []byte // 底图 PNG 字节（带缺口阴影）
	puzzle     []byte // 拼图块 PNG 字节（透明背景）
}

// featureKind 侧边装饰特征的形态
type featureKind int

const (
	featureCircle   featureKind = iota // 圆形齿：以主体边缘中点为圆心的整圆
	featureSquare                      // 方形齿：深度 r、高 2r 的矩形
	featureTriangle                    // 三角齿：底边在主体边缘、尖端朝特征方向的等腰三角形
)

// sideFeature 方形主体一侧的装饰特征
// 凸起与凹陷共用同一区域判定，差异仅在并入蒙版（凸起）还是从蒙版剔除（凹陷）
type sideFeature struct {
	convex bool        // true=凸起（区域并入），false=凹陷（区域剔除）
	kind   featureKind // 形态
	cy     int         // 特征中心纵坐标
	r      int         // 半径（圆形）/ 咬合深度（方形、三角形）
}

// puzzleShape 拼图形状规格
// 核心不变量：方形主体恒占蒙版水平中段 [knobRadius, knobRadius+pieceSize)，
// 因此裁切原点与答案计算（gapX - knobRadius）不受形状影响；
// 装饰特征只出现在主体左右边缘外围，左/右侧各自可有零或一个特征
type puzzleShape struct {
	left  *sideFeature // 左侧特征（nil 表示无）
	right *sideFeature // 右侧特征（nil 表示无）
}

// randomShape 随机生成一个拼图形状规格
// 左右两侧各自独立随机「无特征/凸起/凹陷」与形态、半径、纵向位置；
// 两侧均无特征时强制补一个右侧特征，避免出现毫无特征的纯方形轮廓
//
// 返回值：
//   - puzzleShape: 形状规格
func randomShape() puzzleShape {
	s := puzzleShape{}
	// 0=无特征，1=凸起，2=凹陷
	if k := randInt(0, 2); k != 0 {
		s.left = randomSideFeature(k == 1)
	}
	if k := randInt(0, 2); k != 0 {
		s.right = randomSideFeature(k == 1)
	}
	if s.left == nil && s.right == nil {
		s.right = randomSideFeature(true)
	}
	return s
}

// randomSideFeature 随机生成一个侧边装饰特征
// 半径/深度在 [6, knobRadius] 内随机（画布左右各预留 knobRadius，保证不越界），
// 纵向位置在 [r, pieceSize-r] 内连续随机，保证特征完整落在画布内
//
// 参数：
//   - convex: 是否凸起
//
// 返回值：
//   - *sideFeature: 特征
func randomSideFeature(convex bool) *sideFeature {
	r := randInt(6, knobRadius)
	return &sideFeature{
		convex: convex,
		kind:   featureKind(randInt(0, 2)),
		cy:     randInt(r, pieceSize-r),
		r:      r,
	}
}

// drawChallenge 程序化生成一次完整挑战：随机抽象底图、随机缺口位置、随机拼图形状、
// 三一致诱饵阴影（同形/同尺寸/同行）、裁切拼图块
//
// 返回值：
//   - *challengeImage: 底图与拼图块的 PNG 字节
//   - int: 缺口左上角横坐标（底图坐标系）
//   - int: 缺口左上角纵坐标（底图坐标系）
//   - error: PNG 编码失败时返回
//
// 使用示例：
//
//	bg, gapX, gapY, err := drawChallenge()
func drawChallenge() (*challengeImage, int, int, error) {
	gapX := randInt(gapXMin, gapXMax)
	gapY := randInt(gapYMin, gapYMax)
	v := randomShape()
	mask := buildPuzzleMask(v)
	style := randomGapStyle()

	bg := drawBackground()
	punchGap(bg, gapX-knobRadius, gapY, mask, style)
	drawDecoy(bg, gapY, mask, style)

	puzzle, err := cutPuzzle(bg, gapX, gapY, mask)
	if err != nil {
		return nil, 0, 0, err
	}
	background, err := encodePNG(bg)
	if err != nil {
		return nil, 0, 0, err
	}
	return &challengeImage{background: background, puzzle: puzzle}, gapX, gapY, nil
}

// drawBackground 绘制随机抽象底图：双色对角渐变叠加半透明圆形与斜向色带
// 全部像素由程序计算生成，不使用任何外部图片素材
//
// 返回值：
//   - *image.RGBA: 底图
func drawBackground() *image.RGBA {
	bg := image.NewRGBA(image.Rect(0, 0, bgWidth, bgHeight))
	c1 := randomHSLColor(randInt(0, 359), randInt(45, 65), randInt(62, 78))
	c2 := randomHSLColor(randInt(0, 359), randInt(45, 65), randInt(30, 45))

	// 对角渐变底色：以 (x+y)/(w+h) 为插值比例
	for y := 0; y < bgHeight; y++ {
		for x := 0; x < bgWidth; x++ {
			t := float64(x+y) / float64(bgWidth+bgHeight)
			bg.Set(x, y, lerpColor(c1, c2, t))
		}
	}

	// 叠加若干半透明圆形，营造层次感
	for i := 0; i < randInt(6, 9); i++ {
		cx := randInt(0, bgWidth)
		cy := randInt(0, bgHeight)
		r := randInt(18, 60)
		c := randomHSLColor(randInt(0, 359), randInt(40, 70), randInt(60, 92))
		c.A = uint8(randInt(24, 52))
		for y := max(cy-r, 0); y < min(cy+r, bgHeight); y++ {
			for x := max(cx-r, 0); x < min(cx+r, bgWidth); x++ {
				dx, dy := x-cx, y-cy
				if dx*dx+dy*dy <= r*r {
					blendPixel(bg, x, y, c)
				}
			}
		}
	}

	// 叠加斜向半透明色带：沿 (x+y) 方向按固定周期渲染
	bandColor := randomHSLColor(randInt(0, 359), randInt(50, 80), randInt(75, 95))
	bandColor.A = uint8(randInt(14, 30))
	period := randInt(56, 96)
	bandWidth := randInt(10, 22)
	offset := randInt(0, period)
	for y := 0; y < bgHeight; y++ {
		for x := 0; x < bgWidth; x++ {
			if (x+y+offset)%period < bandWidth {
				blendPixel(bg, x, y, bandColor)
			}
		}
	}
	return bg
}

// buildPuzzleMask 按形状规格构建拼图块蒙版（62×44）
// 生成顺序：先填充方形主体（恒占水平中段，不变量），再逐个应用左右侧特征
// （凸起并入蒙版、凹陷从蒙版剔除）
//
// 参数：
//   - s: 拼图形状规格
//
// 返回值：
//   - *image.Alpha: 形状蒙版，255 表示属于拼图块，0 表示透明
func buildPuzzleMask(s puzzleShape) *image.Alpha {
	mask := image.NewAlpha(image.Rect(0, 0, puzzleWidth, pieceSize))
	bodyL, bodyR := knobRadius, knobRadius+pieceSize

	// 方形主体
	for y := 0; y < pieceSize; y++ {
		for x := bodyL; x < bodyR; x++ {
			mask.SetAlpha(x, y, color.Alpha{A: 255})
		}
	}

	// 侧边特征：凸起并入、凹陷剔除；特征区域与主体部分重叠时
	// （凹陷向内咬合、凸起在边缘内侧）操作语义自然成立
	applyFeature := func(f *sideFeature, edgeX int) {
		if f == nil {
			return
		}
		for y := 0; y < pieceSize; y++ {
			for x := 0; x < puzzleWidth; x++ {
				if !inFeatureRegion(f, x, y, edgeX) {
					continue
				}
				if f.convex {
					mask.SetAlpha(x, y, color.Alpha{A: 255})
				} else {
					mask.SetAlpha(x, y, color.Alpha{})
				}
			}
		}
	}
	applyFeature(s.left, bodyL)
	applyFeature(s.right, bodyR)
	return mask
}

// inFeatureRegion 判断 (x, y) 是否落在以 edgeX 为基准边的特征区域内
// 三种形态的区域都以特征中心 (edgeX, cy) 为基准、r 为尺度：
// 圆形为整圆，方形为 r 见方，三角形为底边在基准边、沿 dx 方向线性收缩至尖端的菱形域
// （菱形域在主体外侧的一半即可见的凸齿/咬合轮廓，内侧一半与主体重叠无副作用）
//
// 参数：
//   - f: 侧边特征
//   - x: 横坐标（蒙版坐标系）
//   - y: 纵坐标（蒙版坐标系）
//   - edgeX: 主体边缘横坐标
//
// 返回值：
//   - bool: 是否在特征区域内
func inFeatureRegion(f *sideFeature, x, y, edgeX int) bool {
	dx, dy := x-edgeX, y-f.cy
	if dx < 0 {
		dx = -dx
	}
	if dy < 0 {
		dy = -dy
	}
	switch f.kind {
	case featureCircle:
		return dx*dx+dy*dy <= f.r*f.r
	case featureSquare:
		return dx <= f.r && dy <= f.r
	case featureTriangle:
		return dx <= f.r && dy <= f.r-dx
	}
	return false
}

// gapStyle 缺口阴影渲染参数
// 真缺口与诱饵共用同一套参数：若两次渲染各自随机深浅，
// 「拼图内容明暗 vs 阴影深浅」会成为一个低成本的过滤线索（人和机器都能利用）
type gapStyle struct {
	tone   color.RGBA // 阴影基色
	base   int        // 基准透明度
	jitter int        // 逐像素抖动幅度
}

// randomGapStyle 随机生成一套阴影渲染参数
//
// 返回值：
//   - gapStyle: 阴影渲染参数
func randomGapStyle() gapStyle {
	return gapStyle{
		tone: color.RGBA{
			R: uint8(randInt(10, 40)),
			G: uint8(randInt(8, 36)),
			B: uint8(randInt(16, 48)),
			A: 255,
		},
		base:   randInt(64, 104),
		jitter: randInt(10, 22),
	}
}

// punchGap 以 (x0, y0) 为蒙版左上角原点，按给定渲染参数在底图上叠加阴影
// 逐像素抖动量在参数区间内随机，边缘加深模拟真实阴影暗边，
// 破坏「均匀颜色差分」式的缺口识别
//
// 参数：
//   - bg: 底图
//   - x0: 蒙版左上角横坐标（底图坐标系）
//   - y0: 蒙版左上角纵坐标（底图坐标系）
//   - mask: 形状蒙版
//   - st: 阴影渲染参数（真缺口与诱饵共用同一套）
func punchGap(bg *image.RGBA, x0, y0 int, mask *image.Alpha, st gapStyle) {
	for y := 0; y < pieceSize; y++ {
		for x := 0; x < puzzleWidth; x++ {
			if mask.AlphaAt(x, y).A == 0 {
				continue
			}
			a := st.base + randInt(-st.jitter, st.jitter)
			if isEdgePixel(mask, x, y) {
				// 边缘像素加深，形成暗边渐变
				a = a * 3 / 2
			}
			if a > 255 {
				a = 255
			}
			c := st.tone
			c.A = uint8(a)
			blendPixel(bg, x0+x, y0+y, c)
		}
	}
}

// drawDecoy 在底图上绘制一个与真缺口同形状、同尺寸、同深浅的诱饵阴影，
// 但强制与真缺口异行（垂直方向不重叠）——
// 真缺口永远在拼图滑动的行上，人眼按行即可分辨，避免同行双阴影对真人的干扰；
// 形状/尺寸线索对「截图找暗块」式低端机器人仍然有效（需轮廓匹配才能排除）
// 合法 gapY 下恒能找到落点（上下合法带并集覆盖全区间），每次取图均放置诱饵
//
// 参数：
//   - bg: 底图
//   - gapY: 真缺口左上角纵坐标（底图坐标系）
//   - mask: 真缺口的形状蒙版（诱饵直接复用）
//   - st: 阴影渲染参数（与真缺口共用）
func drawDecoy(bg *image.RGBA, gapY int, mask *image.Alpha, st gapStyle) {
	if x, y, ok := pickDecoyRect(gapY); ok {
		punchGap(bg, x, y, mask, st)
	}
}

// pickDecoyRect 为诱饵阴影随机选取一个合法落点
// 约束：与真缺口行垂直不重叠（诱饵行整体位于真缺口行上方或下方）、
// 完整落在底图内（留 margin）、避开拼图块初始覆盖区（decoyXMin）
// 实现：直接在合法 y 区间内随机，而非全带随机后拒绝重试——
// 中间位置的 gapY 合法带极窄（如 gapY=62 时仅 14/101），拒绝重试存在可观测的失败概率
// 覆盖性：真缺口 gapY ∈ [gapYMin, gapYMax]，当 gapY ≥ 53 时上方带非空（y ≤ gapY-pieceSize），
// 当 gapY ≤ 63 时下方带非空（y ≥ gapY+pieceSize），两个条件并集覆盖全部合法 gapY，
// 因此 ok=false 仅在两带同时为空时出现，合法 gapY 下不会发生，每次取图必有诱饵落点
//
// 参数：
//   - gapY: 真缺口左上角纵坐标（底图坐标系）
//
// 返回值：
//   - int: 诱饵蒙版左上角横坐标（ok=true 时有效）
//   - int: 诱饵蒙版左上角纵坐标（ok=true 时有效）
//   - bool: 是否找到合法落点（合法 gapY 下恒为 true）
func pickDecoyRect(gapY int) (int, int, bool) {
	// 与真缺口行垂直不重叠要求 y+pieceSize < gapY 或 y > gapY+pieceSize（严格不等），
	// 故上方带上界为 gapY-pieceSize-1，下方带下界为 gapY+pieceSize+1
	upperMin, upperMax := decoyMargin, gapY-pieceSize-1
	lowerMin, lowerMax := gapY+pieceSize+1, bgHeight-pieceSize-decoyMargin
	upperOK := upperMax >= upperMin
	lowerOK := lowerMax >= lowerMin
	if !upperOK && !lowerOK {
		return 0, 0, false
	}

	// 两侧均可用时随机选一侧（保持诱饵分布随机性），再在选中带内均匀取 y
	if upperOK && (!lowerOK || randInt(0, 1) == 0) {
		return randInt(decoyXMin, bgWidth-puzzleWidth-decoyMargin), randInt(upperMin, upperMax), true
	}
	return randInt(decoyXMin, bgWidth-puzzleWidth-decoyMargin), randInt(lowerMin, lowerMax), true
}

// cutPuzzle 从底图中按蒙版裁切拼图块，并给边缘加一圈高光提升辨识度
// 裁切原点为 (gapX-knobRadius, gapY)，保证拼图块拖到缺口位置时像素完全对齐
//
// 参数：
//   - bg: 底图
//   - gapX: 缺口左上角横坐标
//   - gapY: 缺口左上角纵坐标
//   - mask: 拼图形状蒙版
//
// 返回值：
//   - []byte: 拼图块 PNG 字节（透明背景）
//   - error: PNG 编码失败时返回
func cutPuzzle(bg *image.RGBA, gapX, gapY int, mask *image.Alpha) ([]byte, error) {
	puzzle := image.NewRGBA(image.Rect(0, 0, puzzleWidth, pieceSize))
	for y := 0; y < pieceSize; y++ {
		for x := 0; x < puzzleWidth; x++ {
			a := mask.AlphaAt(x, y).A
			if a == 0 {
				continue
			}
			r, g, b, _ := bg.At(gapX-knobRadius+x, gapY+y).RGBA()
			pixel := color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: a}

			// 边缘像素混入白色高光：蒙版非零但相邻存在零值
			if isEdgePixel(mask, x, y) {
				pixel.R = lighten(pixel.R, 56)
				pixel.G = lighten(pixel.G, 56)
				pixel.B = lighten(pixel.B, 56)
			}
			puzzle.Set(x, y, pixel)
		}
	}
	return encodePNG(puzzle)
}

// isEdgePixel 判断蒙版中 (x, y) 是否为形状边缘（四邻域内存在透明像素）
//
// 参数：
//   - mask: 拼图形状蒙版
//   - x: 横坐标
//   - y: 纵坐标
//
// 返回值：
//   - bool: 是否为边缘像素
func isEdgePixel(mask *image.Alpha, x, y int) bool {
	for _, d := range [4][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}} {
		nx, ny := x+d[0], y+d[1]
		if nx < 0 || ny < 0 || nx >= puzzleWidth || ny >= pieceSize {
			return true
		}
		if mask.AlphaAt(nx, ny).A == 0 {
			return true
		}
	}
	return false
}

// blendPixel 以 src-over 方式把带透明度的颜色混合到目标像素
//
// 参数：
//   - img: 目标图像
//   - x: 横坐标
//   - y: 纵坐标
//   - c: 待混合的半透明颜色
func blendPixel(img *image.RGBA, x, y int, c color.RGBA) {
	if c.A == 0 {
		return
	}
	r, g, b, _ := img.At(x, y).RGBA()
	dst := [3]uint8{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8)}
	src := [3]uint8{c.R, c.G, c.B}
	a := float64(c.A) / 255.0
	img.Set(x, y, color.RGBA{
		R: uint8(float64(dst[0])*(1-a) + float64(src[0])*a),
		G: uint8(float64(dst[1])*(1-a) + float64(src[1])*a),
		B: uint8(float64(dst[2])*(1-a) + float64(src[2])*a),
		A: 255,
	})
}

// lerpColor 按比例 t 在两色间线性插值
//
// 参数：
//   - from: 起始颜色
//   - to: 结束颜色
//   - t: 插值比例，0 返回 from，1 返回 to
//
// 返回值：
//   - color.RGBA: 插值结果
func lerpColor(from, to color.RGBA, t float64) color.RGBA {
	mix := func(a, b uint8) uint8 {
		return uint8(float64(a)*(1-t) + float64(b)*t)
	}
	return color.RGBA{R: mix(from.R, to.R), G: mix(from.G, to.G), B: mix(from.B, to.B), A: 255}
}

// randomHSLColor 按给定 HSL 参数生成颜色（H 单位为度，S/L 单位为百分数）
//
// 参数：
//   - h: 色相（0-359）
//   - s: 饱和度（0-100）
//   - l: 亮度（0-100）
//
// 返回值：
//   - color.RGBA: 不透明颜色
func randomHSLColor(h, s, l int) color.RGBA {
	hf := float64(h) / 360.0
	sf := float64(s) / 100.0
	lf := float64(l) / 100.0

	var r, g, b float64
	if sf == 0 {
		r, g, b = lf, lf, lf
	} else {
		q := lf * (1 + sf)
		p := 2*lf - q
		r = hueToRGB(p, q, hf+1.0/3.0)
		g = hueToRGB(p, q, hf)
		b = hueToRGB(p, q, hf-1.0/3.0)
	}
	return color.RGBA{
		R: uint8(math.Round(r * 255)),
		G: uint8(math.Round(g * 255)),
		B: uint8(math.Round(b * 255)),
		A: 255,
	}
}

// hueToRGB HSL 转 RGB 的单通道辅助函数
//
// 参数：
//   - p: 中间量
//   - q: 中间量
//   - t: 色相通道分量
//
// 返回值：
//   - float64: 通道值（0-1）
func hueToRGB(p, q, t float64) float64 {
	if t < 0 {
		t++
	}
	if t > 1 {
		t--
	}
	switch {
	case t < 1.0/6.0:
		return p + (q-p)*6*t
	case t < 1.0/2.0:
		return q
	case t < 2.0/3.0:
		return p + (q-p)*(2.0/3.0-t)*6
	}
	return p
}

// lighten 将通道值向白色方向提亮指定幅度（不超过 255）
//
// 参数：
//   - v: 原通道值
//   - amount: 提亮幅度
//
// 返回值：
//   - uint8: 提亮后的通道值
func lighten(v uint8, amount uint8) uint8 {
	rest := 255 - int(v)
	if int(amount) > rest {
		amount = uint8(rest)
	}
	return v + amount
}

// encodePNG 将图像编码为 PNG 字节
//
// 参数：
//   - img: 待编码图像
//
// 返回值：
//   - []byte: PNG 字节
//   - error: 编码失败时返回
func encodePNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
