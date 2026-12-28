package craftmatrix.lobby;

import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;

/** Decides which server gets which spot. */
final class Places {
    private Places() {}

    /**
     * Returns the server of each spot, by the number of the spot. A server
     * keeps its spot while it is in the list. The others take the free spots
     * in order.
     *
     * @param spots the numbers of all spots, lowest first
     * @param taken the server that each spot had until now
     * @param servers the ids of all servers, in order
     */
    static Map<Integer, String> assign(List<Integer> spots, Map<Integer, String> taken, List<String> servers) {
        Map<Integer, String> out = new HashMap<>();
        Set<String> placed = new HashSet<>();
        for (int spot : spots) {
            String id = taken.get(spot);
            if (id != null && servers.contains(id) && placed.add(id)) {
                out.put(spot, id);
            }
        }
        var waiting = servers.stream().filter(id -> !placed.contains(id)).distinct().iterator();
        for (int spot : spots) {
            if (!out.containsKey(spot) && waiting.hasNext()) {
                out.put(spot, waiting.next());
            }
        }
        return out;
    }
}
