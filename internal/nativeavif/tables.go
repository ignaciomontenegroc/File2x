package nativeavif

// Normative numeric data from the AV1 Bitstream & Decoding Process
// Specification, sections 9.2 and 9.3 (https://aomediacodec.github.io/av1-spec/).
// Only 4x4, 2-D, qindex 0, key-frame DC prediction contexts are needed.
// Tables indexed by plane type use 0 for Y and 1 for both U and V.
var scan = [...]int{0, 1, 4, 8, 5, 2, 3, 6, 9, 12, 13, 10, 7, 11, 14, 15}

type models struct {
	partitionCDF                    [4][4]distribution
	yModeCDF, uvModeCDF, uvLargeCDF distribution
	skipCDF                         [3]distribution
	filterCDF                       [4]distribution
	zeroCDF                         [13]distribution
	eobCDF                          [2]distribution
	extraCDF, signCDF               [2][3]distribution
	lastCDF                         [2][4]distribution
	baseCDF                         [2][16]distribution
	rangeCDF                        [2][21]distribution
}

var defaults = models{
	filterCDF:  [4]distribution{dist(4621), dist(7866), dist(12408), dist(22343)},
	uvLargeCDF: dist(22631, 24152, 25378, 25661, 25986, 26520, 27055, 27923, 28244, 30059, 30941, 31961),
	partitionCDF: [4][4]distribution{
		{
			dist(19132, 25510, 30392),
			dist(13928, 19855, 28540),
			dist(12522, 23679, 28629),
			dist(9896, 18783, 25853),
		},
		{
			dist(15597, 20929, 24571, 26706, 27664, 28821, 29601, 30571, 31902),
			dist(7925, 11043, 16785, 22470, 23971, 25043, 26651, 28701, 29834),
			dist(5414, 13269, 15111, 20488, 22360, 24500, 25537, 26336, 32117),
			dist(2662, 6362, 8614, 20860, 23053, 24778, 26436, 27829, 31171),
		},
		{
			dist(18462, 20920, 23124, 27647, 28227, 29049, 29519, 30178, 31544),
			dist(7689, 9060, 12056, 24992, 25660, 26182, 26951, 28041, 29052),
			dist(6015, 9009, 10062, 24544, 25409, 26545, 27071, 27526, 32047),
			dist(1394, 2208, 2796, 28614, 29061, 29466, 29840, 30185, 31899),
		},
		{
			dist(20137, 21547, 23078, 29566, 29837, 30261, 30524, 30892, 31724),
			dist(6732, 7490, 9497, 27944, 28250, 28515, 28969, 29630, 30104),
			dist(5945, 7663, 8348, 28683, 29117, 29749, 30064, 30298, 32238),
			dist(870, 1212, 1487, 31198, 31394, 31574, 31743, 31881, 32332),
		},
	},

	yModeCDF:  dist(15588, 17027, 19338, 20218, 20682, 21110, 21825, 23244, 24189, 28165, 29093, 30466),
	uvModeCDF: dist(10407, 11208, 12900, 13181, 13823, 14175, 14899, 15656, 15986, 20086, 20995, 22455, 24212),
	skipCDF:   [3]distribution{dist(31671), dist(16515), dist(4576)},
	zeroCDF:   [13]distribution{dist(31849), dist(5892), dist(12112), dist(21935), dist(20289), dist(27473), dist(32487), dist(7654), dist(19473), dist(29984), dist(9961), dist(30242), dist(32117)},
	eobCDF:    [2]distribution{dist(840, 1039, 1980, 4895), dist(3247, 4950, 9688, 14563)},
	extraCDF:  [2][3]distribution{{dist(16961), dist(17223), dist(7621)}, {dist(19069), dist(22525), dist(13377)}},
	signCDF:   [2][3]distribution{{dist(125 * 128), dist(102 * 128), dist(147 * 128)}, {dist(119 * 128), dist(101 * 128), dist(135 * 128)}},
	lastCDF: [2][4]distribution{
		{dist(17837, 29055), dist(29600, 31446), dist(30844, 31878), dist(24926, 28948)},
		{dist(21365, 30026), dist(30512, 32423), dist(31658, 32621), dist(29630, 31881)},
	},

	// Base contexts 11..20 never occur in a square 4x4 transform, so the
	// entries for context 21 onward are stored starting at index 11.
	baseCDF: [2][16]distribution{
		{
			dist(4034, 8930, 12727), dist(18082, 29741, 31877), dist(12596, 26124, 30493),
			dist(9446, 21118, 27005), dist(6308, 15141, 21279), dist(2463, 6357, 9783),
			dist(20667, 30546, 31929), dist(13043, 26123, 30134), dist(8151, 18757, 24778),
			dist(5255, 12839, 18632), dist(2820, 7206, 11161),
			dist(15736, 27553, 30604), dist(11210, 23794, 28787), dist(5947, 13874, 19701),
			dist(4215, 9323, 13891), dist(2833, 6462, 10059),
		},
		{
			dist(6302, 16444, 21761), dist(23040, 31538, 32475), dist(15196, 28452, 31496),
			dist(10020, 22946, 28514), dist(6533, 16862, 23501), dist(3538, 9816, 15076),
			dist(24444, 31875, 32525), dist(15881, 28924, 31635), dist(9922, 22873, 28466),
			dist(6527, 16966, 23691), dist(4114, 11303, 17220),
			dist(20201, 30770, 32209), dist(14754, 28071, 31258), dist(8378, 20186, 26517),
			dist(5916, 15299, 21978), dist(4268, 11583, 17901),
		},
	},

	rangeCDF: [2][21]distribution{
		{
			dist(14298, 20718, 24174), dist(12536, 19601, 23789), dist(8712, 15051, 19503),
			dist(6170, 11327, 15434), dist(4742, 8926, 12538), dist(3803, 7317, 10546),
			dist(1696, 3317, 4871), dist(14392, 19951, 22756), dist(15978, 23218, 26818),
			dist(12187, 19474, 23889), dist(9176, 15640, 20259), dist(7068, 12655, 17028),
			dist(5656, 10442, 14472), dist(2580, 4992, 7244), dist(12136, 18049, 21426),
			dist(13784, 20721, 24481), dist(10836, 17621, 21900), dist(8372, 14444, 18847),
			dist(6523, 11779, 16000), dist(5337, 9898, 13760), dist(3034, 5860, 8462),
		},
		{
			dist(15967, 22905, 26286), dist(13534, 20654, 24579), dist(9504, 16092, 20535),
			dist(6975, 12568, 16903), dist(5364, 10091, 14020), dist(4357, 8370, 11857),
			dist(2506, 4934, 7218), dist(23032, 28815, 30936), dist(19540, 26704, 29719),
			dist(15158, 22969, 27097), dist(11408, 18865, 23650), dist(8885, 15448, 20250),
			dist(7108, 12853, 17416), dist(4231, 8041, 11480), dist(19823, 26490, 29156),
			dist(18890, 25929, 28932), dist(15660, 23491, 27433), dist(12147, 19776, 24488),
			dist(9728, 16774, 21649), dist(7919, 14277, 19066), dist(5440, 10170, 14185),
		},
	},
}
