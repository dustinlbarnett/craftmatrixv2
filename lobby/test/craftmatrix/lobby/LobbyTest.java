package craftmatrix.lobby;

import java.io.IOException;
import java.util.List;
import java.util.Map;

/** The parts that need no server. build.sh runs it. */
final class LobbyTest {
    public static void main(String[] args) throws IOException {
        List<Integer> three = List.of(1, 2, 3);
        same(Places.assign(three, Map.of(), List.of("a", "b")), Map.of(1, "a", 2, "b"));
        // One that stays keeps its spot, and a new one fills the gap.
        same(Places.assign(three, Map.of(1, "a", 2, "b", 3, "c"), List.of("d", "c", "b")), Map.of(1, "d", 2, "b", 3, "c"));
        same(Places.assign(three, Map.of(3, "a"), List.of("a", "b", "c", "d")), Map.of(3, "a", 1, "b", 2, "c"));
        same(Places.assign(List.of(), Map.of(), List.of("a")), Map.of());
        same(Places.assign(three, Map.of(1, "a", 2, "a"), List.of("a")), Map.of(1, "a"));

        same(ServerList.parse("{\"servers\":[{\"id\":\"1\",\"name\":\"survival\",\"state\":\"online\"},{\"id\":\"2\",\"name\":\"x\"},{\"id\":\"3\"},null]}"),
            List.of(new ServerList.Server("1", "survival", "online"), new ServerList.Server("2", "x", "offline")));
        for (String bad : List.of("", "{}", "[", "{\"servers\":3}")) {
            try {
                ServerList.parse(bad);
            } catch (IOException e) {
                continue;
            }
            throw new AssertionError("accepted " + bad);
        }
    }

    private static void same(Object got, Object want) {
        if (!got.equals(want)) {
            throw new AssertionError("got " + got + ", want " + want);
        }
    }
}
